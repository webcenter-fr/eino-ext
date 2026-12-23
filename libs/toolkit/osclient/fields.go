package osclient

import (
	"context"
	"path"
	"slices"
	"sort"
	"strings"

	"emperror.dev/errors"
	opensearchv4 "github.com/disaster37/opensearch/v4"
	"github.com/disaster37/opensearch/v4/api"
	"github.com/disaster37/opensearch/v4/querydsl"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
)

// FieldInfo describes a field discovered on one or more indices or index
// patterns. It merges what the mapping (`GET /<indices>/_mapping`) and the
// field capabilities API (`GET /<indices>/_field_caps`) report about the field.
//
// The distinction between the three booleans matters for a query planner:
//
//   - Indexed: the field can be searched (the mapping does not set
//     `index: false`, no ancestor object is `enabled: false`, and the field is
//     searchable in at least one index).
//   - Filterable: the field may be used in a query string / term filter —
//     Indexed, not a metadata field (`_id`, `_index`, `_score`, …) and not
//     living under a disabled object.
//   - Aggregatable: the field has doc values and can be used in aggregations
//     (`keyword`, numeric, `ip`, …); `text` fields are not.
type FieldInfo struct {
	Name          string      `json:"name"`
	Type          string      `json:"type,omitempty"`
	Indexed       bool        `json:"indexed"`
	Filterable    bool        `json:"filterable"`
	Aggregatable  bool        `json:"aggregatable"`
	MetadataField bool        `json:"metadata_field"`
	Enabled       bool        `json:"enabled"`
	MultiFields   []FieldInfo `json:"multi_fields,omitempty"`

	// Indices where the field is present.
	Indices []string `json:"indices,omitempty"`
	// Indices where the field exists but cannot be searched.
	NonSearchableIndices []string `json:"non_searchable_indices,omitempty"`
	// Indices where the field exists but cannot be aggregated.
	NonAggregatableIndices []string `json:"non_aggregatable_indices,omitempty"`
}

// GetMappings returns the index mappings (`GET /<indices>/_mapping`).
// An empty indices slice asks for every index of the cluster.
func GetMappings(ctx context.Context, client opensearchv4.Client, indices []string) (map[string]any, error) {
	if client == nil {
		return nil, errors.New("an OpenSearch client is required to get mappings")
	}
	mappings, err := client.Indices().GetMapping(ctx, indices)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get mappings for indices %s", formatIndices(indices))
	}
	return mappings, nil
}

// GetFieldCaps returns the field capabilities (`GET /<indices>/_field_caps`).
// The OpenSearch client maps a 404 response to an empty (non-nil) response, so
// a missing index yields no fields rather than an error.
//
// When fields is empty, it defaults to ["*"] (all fields): the underlying
// client omits the `fields` query parameter for an empty slice, and the
// server rejects the request with `400: specified fields can't be null or
// empty`.
func GetFieldCaps(ctx context.Context, client opensearchv4.Client, indices, fields []string) (*querydsl.FieldCapsResponse, error) {
	if client == nil {
		return nil, errors.New("an OpenSearch client is required to get field capabilities")
	}
	if len(fields) == 0 {
		fields = []string{"*"}
	}
	caps, err := client.Search().FieldCaps(ctx, &api.FieldCapsRequest{Indices: indices, Fields: fields})
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get field capabilities for indices %s", formatIndices(indices))
	}
	return caps, nil
}

// WalkMapping flattens the `properties` tree of an index mapping into a map
// keyed by the dotted field path. Nested objects are walked recursively; multi
// fields (the `fields` sub-map of a mapping node) are NOT flattened, they stay
// attached to their parent node so callers can expose them as sub-fields.
//
// The argument may be either a full `_mapping` entry ({"mappings": {...}}) or
// the mappings node itself ({"properties": {...}}).
func WalkMapping(mappings map[string]any) map[string]map[string]any {
	flat := flattenMappings(mappings)
	out := make(map[string]map[string]any, len(flat))
	for _, f := range flat {
		out[f.Path] = f.Node
	}
	return out
}

// IsIndexedFromMapping reports whether a mapping node describes a searchable
// field. ancestorsDisabled must be true when any ancestor object declares
// `enabled: false`, which disables indexing for the whole sub-tree.
//
// Rules:
//   - an ancestor object with `enabled: false` disables the field;
//   - the node itself with `enabled: false` disables the field;
//   - the node with `index: false` disables the field;
//   - otherwise the field is indexed (text, keyword, numeric, date, …).
func IsIndexedFromMapping(m map[string]any, ancestorsDisabled bool) bool {
	if ancestorsDisabled {
		return false
	}
	if v, ok := boolValue(m["enabled"]); ok && !v {
		return false
	}
	if v, ok := boolValue(m["index"]); ok && !v {
		return false
	}
	return true
}

// DiscoverFields merges the index mappings and the field capabilities to
// describe every field of the given indices. It returns fields sorted by name.
//
// indices may be concrete index names or index patterns. fields optionally
// restricts the discovery to a subset: an entry may be an exact field name or a
// wildcard pattern such as `event.*`. maxFields caps the number of returned
// fields; a value <= 0 means "no cap".
func DiscoverFields(ctx context.Context, client opensearchv4.Client, indices []string, fields []string, maxFields int) ([]FieldInfo, error) {
	mappings, err := GetMappings(ctx, client, indices)
	if err != nil {
		return nil, err
	}

	caps, err := GetFieldCaps(ctx, client, indices, fields)
	if err != nil {
		return nil, err
	}
	if caps == nil {
		caps = &querydsl.FieldCapsResponse{}
	}

	entries, subFields := collectMappingEntries(mappings)

	names := make(map[string]struct{}, len(entries)+len(caps.Fields))
	for name := range entries {
		if matchesAnyField(fields, name) {
			names[name] = struct{}{}
		}
	}
	for name := range caps.Fields {
		if _, isSubField := subFields[name]; isSubField {
			// Multi fields are exposed through their parent's MultiFields.
			continue
		}
		if matchesAnyField(fields, name) {
			names[name] = struct{}{}
		}
	}

	sorted := toolutil.SortedKeys(names)

	if maxFields > 0 && len(sorted) > maxFields {
		sorted = sorted[:maxFields]
	}

	out := make([]FieldInfo, 0, len(sorted))
	for _, name := range sorted {
		out = append(out, buildFieldInfo(name, entries[name], caps))
	}
	return out, nil
}

// mappingEntry aggregates what the mapping of every index says about a field.
type mappingEntry struct {
	node              map[string]any
	ancestorsDisabled bool
	enabled           bool
	indexed           bool
	indices           []string
}

// collectMappingEntries flattens the mappings of every index and aggregates
// them per field path. It also returns the set of multi field paths (such as
// `message.keyword`) so callers do not list them twice.
func collectMappingEntries(mappings map[string]any) (map[string]*mappingEntry, map[string]struct{}) {
	entries := map[string]*mappingEntry{}
	subFields := map[string]struct{}{}

	for _, indexName := range toolutil.SortedKeys(mappings) {
		indexMapping, ok := mappings[indexName].(map[string]any)
		if !ok {
			continue
		}
		for _, flat := range flattenMappings(indexMapping) {
			if isObjectNode(flat.Node) {
				// Object nodes are containers, not queryable fields.
				continue
			}
			entry, exists := entries[flat.Path]
			if !exists {
				entry = &mappingEntry{node: flat.Node, ancestorsDisabled: flat.AncestorsDisabled}
				entries[flat.Path] = entry
			}
			entry.enabled = entry.enabled || !flat.AncestorsDisabled
			entry.indexed = entry.indexed || IsIndexedFromMapping(flat.Node, flat.AncestorsDisabled)
			entry.indices = appendUnique(entry.indices, indexName)

			for _, sub := range multiFieldNames(flat.Path, flat.Node) {
				subFields[sub] = struct{}{}
			}
		}
	}

	return entries, subFields
}

// buildFieldInfo merges the mapping entry and the field capabilities of a
// single field.
func buildFieldInfo(name string, entry *mappingEntry, caps *querydsl.FieldCapsResponse) FieldInfo {
	info := FieldInfo{Name: name, Enabled: true}
	mappingIndexed := true

	if entry != nil {
		info.Type = mappingType(entry.node)
		info.Enabled = entry.enabled
		info.Indices = entry.indices
		mappingIndexed = entry.indexed
	}

	if fieldCaps, known := caps.Fields[name]; known {
		merged := mergeFieldCaps(fieldCaps)
		info.Indexed = merged.searchable && mappingIndexed
		info.Aggregatable = merged.aggregatable
		info.MetadataField = merged.metadata
		if info.Type == "" {
			info.Type = merged.typ
		}
		info.Indices = unionSorted(info.Indices, merged.indices)
		info.NonSearchableIndices = merged.nonSearchable
		info.NonAggregatableIndices = merged.nonAggregatable
	} else {
		// Unknown to _field_caps: the field exists in the mapping but is not
		// searchable anywhere (index: false, or absent from every index).
		info.Indexed = false
		info.Aggregatable = false
	}

	info.Filterable = info.Indexed && !info.MetadataField && info.Enabled
	info.MultiFields = buildMultiFields(name, entry, caps)
	return info
}

// buildMultiFields describes the multi fields (sub-fields) of a field, e.g. the
// `keyword` sub-field of an analysed `message` field.
func buildMultiFields(name string, entry *mappingEntry, caps *querydsl.FieldCapsResponse) []FieldInfo {
	if entry == nil {
		return nil
	}
	names := multiFieldNames(name, entry.node)
	if len(names) == 0 {
		return nil
	}

	subs, _ := entry.node["fields"].(map[string]any)
	out := make([]FieldInfo, 0, len(names))
	for _, subName := range names {
		subNode, _ := subs[strings.TrimPrefix(subName, name+".")].(map[string]any)
		sub := FieldInfo{Name: subName, Type: mappingType(subNode), Enabled: true}

		mappingIndexed := IsIndexedFromMapping(subNode, false)
		if fieldCaps, known := caps.Fields[subName]; known {
			merged := mergeFieldCaps(fieldCaps)
			sub.Indexed = merged.searchable && mappingIndexed
			sub.Aggregatable = merged.aggregatable
			sub.MetadataField = merged.metadata
			if sub.Type == "" {
				sub.Type = merged.typ
			}
			sub.Indices = merged.indices
			sub.NonSearchableIndices = merged.nonSearchable
			sub.NonAggregatableIndices = merged.nonAggregatable
		}
		sub.Filterable = sub.Indexed && !sub.MetadataField && sub.Enabled
		out = append(out, sub)
	}
	return out
}

// capsMerge is the aggregation of the field capabilities declared by every
// index for one field.
type capsMerge struct {
	typ             string
	searchable      bool
	aggregatable    bool
	metadata        bool
	indices         []string
	nonSearchable   []string
	nonAggregatable []string
}

// mergeFieldCaps merges the per-type field capabilities of one field. A field
// may have several types across indices; it is considered searchable (resp.
// aggregatable) as soon as one index reports it so.
func mergeFieldCaps(types querydsl.FieldCapsType) capsMerge {
	var merged capsMerge
	for _, typeName := range toolutil.SortedKeys(types) {
		fc := types[typeName]
		if merged.typ == "" {
			if fc.Type != "" {
				merged.typ = fc.Type
			} else {
				merged.typ = typeName
			}
		}
		merged.searchable = merged.searchable || fc.Searchable
		merged.aggregatable = merged.aggregatable || fc.Aggregatable
		merged.metadata = merged.metadata || fc.MetadataField
		merged.indices = appendUnique(merged.indices, fc.Indices...)
		merged.nonSearchable = appendUnique(merged.nonSearchable, fc.NonSearchableIndices...)
		merged.nonAggregatable = appendUnique(merged.nonAggregatable, fc.NonAggregatableIndices...)
	}
	sort.Strings(merged.indices)
	sort.Strings(merged.nonSearchable)
	sort.Strings(merged.nonAggregatable)
	return merged
}

// flattenedField is one field of the mapping tree.
type flattenedField struct {
	Path              string
	Node              map[string]any
	AncestorsDisabled bool
}

// flattenMappings walks the mapping tree and returns every field, sorted by
// path, with the disabled state inherited from its ancestors.
func flattenMappings(mappings map[string]any) []flattenedField {
	if mappings == nil {
		return nil
	}
	root := mappings
	if inner, ok := mappings["mappings"].(map[string]any); ok {
		root = inner
	}
	properties, _ := root["properties"].(map[string]any)

	var out []flattenedField
	walkProperties(properties, "", false, &out)
	return out
}

// walkProperties recursively flattens a `properties` node.
func walkProperties(properties map[string]any, prefix string, ancestorsDisabled bool, out *[]flattenedField) {
	if len(properties) == 0 {
		return
	}

	for _, name := range toolutil.SortedKeys(properties) {
		node, ok := properties[name].(map[string]any)
		if !ok {
			continue
		}

		fullPath := name
		if prefix != "" {
			fullPath = prefix + "." + name
		}
		*out = append(*out, flattenedField{Path: fullPath, Node: node, AncestorsDisabled: ancestorsDisabled})

		children, _ := node["properties"].(map[string]any)
		walkProperties(children, fullPath, ancestorsDisabled || isDisabledNode(node), out)
	}
}

// isDisabledNode reports whether a mapping node declares `enabled: false`, which
// disables indexing for its whole sub-tree.
func isDisabledNode(node map[string]any) bool {
	enabled, ok := boolValue(node["enabled"])
	return ok && !enabled
}

// isObjectNode reports whether a mapping node is an object container (it has
// sub-properties) rather than a leaf field. Object nodes are not queryable.
func isObjectNode(node map[string]any) bool {
	_, hasProperties := node["properties"]
	return hasProperties
}

// mappingType returns the mapping type of a node ("text", "keyword", "object",
// …) or an empty string when the mapping does not declare one.
func mappingType(node map[string]any) string {
	if node == nil {
		return ""
	}
	if typ, ok := node["type"].(string); ok {
		return typ
	}
	return ""
}

// multiFieldNames returns the full names of the multi fields of a node.
func multiFieldNames(parent string, node map[string]any) []string {
	if node == nil {
		return nil
	}
	subs, ok := node["fields"].(map[string]any)
	if !ok || len(subs) == 0 {
		return nil
	}

	names := make([]string, 0, len(subs))
	for name := range subs {
		if parent == "" {
			names = append(names, name)
			continue
		}
		names = append(names, parent+"."+name)
	}
	sort.Strings(names)
	return names
}

// matchesAnyField reports whether a field name matches one of the requested
// patterns. An empty pattern list matches everything. Patterns support the `*`
// wildcard (see path.Match), e.g. `event.*`.
func matchesAnyField(patterns []string, name string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, pattern := range patterns {
		if pattern == name {
			return true
		}
		if matched, err := path.Match(pattern, name); err == nil && matched {
			return true
		}
	}
	return false
}

// boolValue interprets a JSON boolean that may also be encoded as a string
// (`"true"` / `"false"`), as OpenSearch accepts both in mappings.
func boolValue(v any) (bool, bool) {
	switch value := v.(type) {
	case bool:
		return value, true
	case string:
		switch strings.ToLower(value) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

// appendUnique appends the values that are not already present, preserving
// order.
func appendUnique(list []string, values ...string) []string {
	for _, value := range values {
		if value == "" || slices.Contains(list, value) {
			continue
		}
		list = append(list, value)
	}
	return list
}

// unionSorted merges two string slices into a sorted, de-duplicated slice.
func unionSorted(a, b []string) []string {
	out := appendUnique(append([]string{}, a...), b...)
	sort.Strings(out)
	return out
}

// formatIndices renders an indices slice for error messages.
func formatIndices(indices []string) string {
	if len(indices) == 0 {
		return "*"
	}
	return strings.Join(indices, ",")
}
