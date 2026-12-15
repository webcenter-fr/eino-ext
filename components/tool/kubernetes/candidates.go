package kubernetes

import (
	"context"
	stderrors "errors"
	"fmt"
	"strings"
	"time"

	"emperror.dev/errors"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	// candidateSearchTimeout bounds the read-only search that looks for close
	// names after a "not found" error. The search is best-effort: its result
	// only enriches the error message and must never delay the failure much.
	candidateSearchTimeout = 3 * time.Second
	candidatePageSize      = 500
	candidateMaxPages      = 4
)

var (
	// podResource identifies pods without a discovery round-trip. Pod logs and
	// pod exec work from a clientset, so they have no resolved kind to hand to
	// the candidate search.
	podResource = resolveResult{
		GVR:    schema.GroupVersionResource{Version: "v1", Resource: "pods"},
		GVK:    schema.GroupVersionKind{Version: "v1", Kind: "Pod"},
		Scoped: true,
	}

	// namespaceResource identifies namespaces for candidate searches and
	// existence checks.
	namespaceResource = schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}
)

// errMissingNamespace signals that the candidate list failed because the
// namespace itself does not exist.
var errMissingNamespace = stderrors.New("namespace not found")

// candidateEntry is a resource name found while searching for close matches.
type candidateEntry struct {
	name      string
	namespace string
}

// candidateSearch is the outcome of a read-only close-name search.
type candidateSearch struct {
	matches  []string
	searched int
	complete bool
}

// missingResourceError builds an actionable "not found" error for a named
// resource. It detects a missing namespace first, then lists close resource
// names, then falls back to the list tool that can discover the exact name.
func (b *baseTool) missingResourceError(ctx context.Context, cluster string, resolved resolveResult, namespace, name string, cause error) error {
	if namespace != "" && isMissingNamespace(cause) {
		return b.missingNamespaceError(ctx, cluster, namespace)
	}

	search, err := b.searchResourceCandidates(ctx, cluster, resolved, namespace, name)
	if stderrors.Is(err, errMissingNamespace) {
		return b.missingNamespaceError(ctx, cluster, namespace)
	}

	scope := resourceScope(resolved, namespace)
	if err != nil {
		return toolutil.NotFoundWithCandidatesError(
			resolved.GVK.Kind, name, scope, nil,
			"The candidate search failed.",
			listHint(resolved, namespace),
		)
	}

	if len(search.matches) > 0 {
		return toolutil.NotFoundWithCandidatesError(
			resolved.GVK.Kind, name, scope, search.matches, "",
			retryHint(resolved, namespace),
		)
	}

	// The API server returns an empty list, not a 404, when a namespace does
	// not exist, so the resource search cannot distinguish the two cases.
	if namespace != "" && !b.namespaceExists(ctx, cluster, namespace) {
		return b.missingNamespaceError(ctx, cluster, namespace)
	}

	return toolutil.NotFoundWithCandidatesError(
		resolved.GVK.Kind, name, scope, nil,
		noCandidateMessage(resolved, namespace, search),
		listHint(resolved, namespace),
	)
}

// missingNamespaceError builds an actionable "not found" error for a namespace
// with close namespace names.
func (b *baseTool) missingNamespaceError(ctx context.Context, cluster, namespace string) error {
	const hint = `Call kubernetes_list with kind "Namespace" and no namespace to discover the exact namespace.`

	search, err := b.searchNamespaceCandidates(ctx, cluster, namespace)
	if err != nil {
		return toolutil.NotFoundWithCandidatesError(
			"Namespace", namespace, "", nil,
			"The candidate search failed.", hint,
		)
	}

	if len(search.matches) > 0 {
		return toolutil.NotFoundWithCandidatesError(
			"Namespace", namespace, "", search.matches, "",
			"Retry with the exact namespace from this list; if several could match the intent, ask the user which one to use.",
		)
	}

	searched := fmt.Sprintf("No close match among %d namespaces.", search.searched)
	if !search.complete {
		searched += " The search stopped early because of a size or time limit."
	}
	return toolutil.NotFoundWithCandidatesError("Namespace", namespace, "", nil, searched, hint)
}

// searchResourceCandidates lists resources of the same kind and keeps the
// names that resemble name. When namespace is empty, every namespace is
// searched and matches are qualified as namespace/name.
func (b *baseTool) searchResourceCandidates(ctx context.Context, cluster string, resolved resolveResult, namespace, name string) (candidateSearch, error) {
	entries, searched, complete, err := b.listCandidateEntries(ctx, cluster, resolved.GVR, namespace)
	if err != nil {
		return candidateSearch{}, err
	}
	return buildCandidateSearch(name, namespace, entries, searched, complete), nil
}

// searchNamespaceCandidates lists namespaces and keeps the names that resemble
// name.
func (b *baseTool) searchNamespaceCandidates(ctx context.Context, cluster, name string) (candidateSearch, error) {
	entries, searched, complete, err := b.listCandidateEntries(ctx, cluster, namespaceResource, "")
	if err != nil {
		return candidateSearch{}, err
	}
	return buildCandidateSearch(name, "", entries, searched, complete), nil
}

// listCandidateEntries lists up to candidatePageSize*candidateMaxPages objects
// and returns their names. It stops early on the search timeout and reports
// whether the listing was complete.
func (b *baseTool) listCandidateEntries(ctx context.Context, cluster string, gvr schema.GroupVersionResource, namespace string) ([]candidateEntry, int, bool, error) {
	c, err := b.dynamicClient(cluster)
	if err != nil {
		return nil, 0, false, err
	}

	searchCtx, cancel := context.WithTimeout(ctx, candidateSearchTimeout)
	defer cancel()

	entries := make([]candidateEntry, 0, candidatePageSize)
	searched := 0
	complete := true
	continueToken := ""
	for page := 0; page < candidateMaxPages; page++ {
		list, err := c.Resource(gvr).Namespace(namespace).List(searchCtx, metav1.ListOptions{
			Limit:    candidatePageSize,
			Continue: continueToken,
		})
		if err != nil {
			if isMissingNamespace(err) {
				return nil, 0, false, errMissingNamespace
			}
			if searched > 0 {
				complete = false
				break
			}
			return nil, 0, false, errors.Wrapf(err, "failed to search %s candidates", gvr.Resource)
		}

		for i := range list.Items {
			entries = append(entries, candidateEntry{
				name:      list.Items[i].GetName(),
				namespace: list.Items[i].GetNamespace(),
			})
		}
		searched += len(list.Items)

		continueToken, err = listContinueToken(list)
		if err != nil {
			return nil, 0, false, err
		}
		if continueToken == "" {
			break
		}
		if page == candidateMaxPages-1 {
			complete = false
		}
	}

	return entries, searched, complete, nil
}

// namespaceExists reports whether a namespace exists. Permission errors and
// timeouts are treated as "exists" so an error message never claims a missing
// namespace on weak evidence.
func (b *baseTool) namespaceExists(ctx context.Context, cluster, namespace string) bool {
	if namespace == "" {
		return true
	}
	c, err := b.dynamicClient(cluster)
	if err != nil {
		return true
	}

	checkCtx, cancel := context.WithTimeout(ctx, candidateSearchTimeout)
	defer cancel()

	_, err = c.Resource(namespaceResource).Get(checkCtx, namespace, metav1.GetOptions{})
	if err == nil {
		return true
	}
	return !apierrors.IsNotFound(err)
}

// emptyNamespaceError returns a namespace-not-found error when a scoped list
// came back empty because the namespace does not exist. A standard API server
// fails the List itself with a namespaces 404 (handled by the isMissingNamespace
// branch), but some fronting proxies answer 200 with an empty list instead;
// the existence check is the only signal for that case, at the cost of one
// extra GET per genuinely empty result.
func (b *baseTool) emptyNamespaceError(ctx context.Context, cluster, namespace string) error {
	if namespace == "" || b.namespaceExists(ctx, cluster, namespace) {
		return nil
	}
	return b.missingNamespaceError(ctx, cluster, namespace)
}

// buildCandidateSearch keeps the entries whose name resembles requested and
// formats them for the error message.
func buildCandidateSearch(requested, namespace string, entries []candidateEntry, searched int, complete bool) candidateSearch {
	known := make([]string, 0, len(entries))
	namespacesByName := make(map[string][]string, len(entries))
	for _, entry := range entries {
		known = append(known, entry.name)
		namespacesByName[entry.name] = append(namespacesByName[entry.name], entry.namespace)
	}

	matches := make([]string, 0, toolutil.MaxCandidates)
	seen := make(map[string]struct{}, toolutil.MaxCandidates)
	for _, matched := range toolutil.CloseMatches(requested, known, toolutil.MaxCandidates) {
		for _, entryNamespace := range namespacesByName[matched] {
			display := matched
			if namespace == "" && entryNamespace != "" {
				display = entryNamespace + "/" + matched
			}
			if _, ok := seen[display]; ok {
				continue
			}
			seen[display] = struct{}{}
			matches = append(matches, display)
			if len(matches) >= toolutil.MaxCandidates {
				break
			}
		}
		if len(matches) >= toolutil.MaxCandidates {
			break
		}
	}

	return candidateSearch{matches: matches, searched: searched, complete: complete}
}

// isMissingNamespace reports whether err is a Kubernetes NotFound caused by the
// namespace rather than by the requested resource.
func isMissingNamespace(err error) bool {
	if err == nil || !apierrors.IsNotFound(err) {
		return false
	}
	var statusErr *apierrors.StatusError
	if !stderrors.As(err, &statusErr) {
		return false
	}
	details := statusErr.ErrStatus.Details
	if details == nil {
		return false
	}
	return strings.EqualFold(details.Kind, "namespace") || strings.EqualFold(details.Kind, "namespaces")
}

// resourceScope locates a resource in an error message.
func resourceScope(resolved resolveResult, namespace string) string {
	if !resolved.Scoped {
		return ""
	}
	if namespace == "" {
		return " (no namespace specified)"
	}
	return fmt.Sprintf(" in namespace %q", namespace)
}

// noCandidateMessage describes the search that found no close name.
func noCandidateMessage(resolved resolveResult, namespace string, search candidateSearch) string {
	location := "in the cluster"
	switch {
	case resolved.Scoped && namespace == "":
		location = "across all namespaces"
	case resolved.Scoped:
		location = fmt.Sprintf("in namespace %q", namespace)
	}

	message := fmt.Sprintf("No close match among %d %s %s.", search.searched, resolved.GVR.Resource, location)
	if !search.complete {
		message += " The search stopped early because of a size or time limit."
	}
	return message
}

// retryHint tells the agent how to use a candidate without guessing.
func retryHint(resolved resolveResult, namespace string) string {
	if resolved.Scoped && namespace == "" {
		return "Retry with the namespace and name from this list; if several could match the intent, ask the user which one to use."
	}
	return "Retry with the exact name from this list; if several could match the intent, ask the user which one to use."
}

// listHint points the agent at the list tool that can discover the exact name.
func listHint(resolved resolveResult, namespace string) string {
	switch {
	case !resolved.Scoped:
		return fmt.Sprintf("Call kubernetes_list with kind %q to discover the exact name.", resolved.GVK.Kind)
	case namespace == "":
		return fmt.Sprintf("Call kubernetes_list with kind %q and no namespace to search all namespaces.", resolved.GVK.Kind)
	default:
		return fmt.Sprintf("Call kubernetes_list with kind %q and namespace %q to discover the exact name.", resolved.GVK.Kind, namespace)
	}
}
