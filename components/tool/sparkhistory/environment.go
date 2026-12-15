package sparkhistory

import (
	"context"
	"sort"
	"strings"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

const (
	sectionRuntime           = "runtime"
	sectionSparkProperties   = "sparkProperties"
	sectionHadoopProperties  = "hadoopProperties"
	sectionSystemProperties  = "systemProperties"
	sectionMetricsProperties = "metricsProperties"
	sectionClasspathEntries  = "classpathEntries"
	sectionResourceProfiles  = "resourceProfiles"
)

// sectionOrder is the fixed output order for environment sections.
var sectionOrder = []string{
	sectionRuntime,
	sectionSparkProperties,
	sectionHadoopProperties,
	sectionSystemProperties,
	sectionMetricsProperties,
	sectionClasspathEntries,
	sectionResourceProfiles,
}

// defaultSections are returned when 'sections' is omitted.
var defaultSections = []string{
	sectionRuntime,
	sectionSparkProperties,
	sectionHadoopProperties,
	sectionResourceProfiles,
}

const environmentDescription = `
** General Purpose **
It returns selected, redacted Spark application environment sections.

** Inputs **
- instance, applicationID, attemptID: application reference.
- sections: any of runtime, sparkProperties, hadoopProperties,
  systemProperties, metricsProperties, classpathEntries, resourceProfiles.
  Defaults to runtime, sparkProperties, hadoopProperties and resourceProfiles.
  System properties, metrics properties and classpath require explicit opt-in.
- propertyPrefix: filter property and classpath names, for example 'spark.sql.'
  for SQL configuration only.
- limit: cap per property/classpath section, default 500, maximum 5000.

** Output **
It returns the requested sections in fixed order, properties sorted by name and
resource profiles sorted by ID. Sensitive keys (passwords, secrets, tokens,
access keys, credentials, authorization) are replaced with '<redacted>' and
values are capped. 'truncatedSections' reports sections capped by 'limit'.

** Diagnosis guidance **
Read configuration before performance: executor memory/cores, shuffle
partitions, AQE settings and serialization can explain an observed skew or
spill. Environment output is a retained snapshot, not live driver state.
`

// EnvironmentParams selects environment sections.
type EnvironmentParams struct {
	Instance       string   `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID  string   `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID      string   `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	Sections       []string `json:"sections,omitempty" validate:"omitempty,max=7,dive,oneof=runtime sparkProperties hadoopProperties systemProperties metricsProperties classpathEntries resourceProfiles" jsonschema:"(optional) Sections to return; defaults to runtime, sparkProperties, hadoopProperties, resourceProfiles."`
	PropertyPrefix string   `json:"propertyPrefix,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Property-name prefix, for example spark.sql."`
	Limit          int      `json:"limit,omitempty" validate:"omitempty,gte=1,lte=5000" jsonschema:"(optional) Cap per property/classpath section, default 500."`
}

// EnvironmentTool implements sparkhistory_environment.
type EnvironmentTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke returns the selected, redacted environment sections.
func (t *EnvironmentTool) Invoke(ctx context.Context, params *EnvironmentParams) (string, error) {
	if err := validateParams(params); err != nil {
		return "", err
	}
	if err := validateApplicationRefParams(params.ApplicationID, params.AttemptID); err != nil {
		return "", err
	}
	requested, err := resolveSections(params.Sections)
	if err != nil {
		return "", err
	}
	client, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}

	limit := params.Limit
	if limit == 0 {
		limit = 500
	}
	config := t.config(params.Instance)
	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	environment, err := client.GetEnvironment(ctx, ref)
	if err != nil {
		return "", errors.Wrap(err, "failed to get Spark application environment")
	}

	output := EnvironmentOutput{}
	propertySections := map[string]propertySection{
		sectionSparkProperties:   {target: &output.SparkProperties, pairs: environment.SparkProperties},
		sectionHadoopProperties:  {target: &output.HadoopProperties, pairs: environment.HadoopProperties},
		sectionSystemProperties:  {target: &output.SystemProperties, pairs: environment.SystemProperties},
		sectionMetricsProperties: {target: &output.MetricsProperties, pairs: environment.MetricsProperties},
		sectionClasspathEntries:  {target: &output.ClasspathEntries, pairs: environment.ClasspathEntries},
	}

	truncated := make([]string, 0, len(requested))
	for _, section := range sectionOrder {
		if !requested[section] {
			continue
		}
		if spec, ok := propertySections[section]; ok {
			properties, wasTruncated := selectProperties(spec.pairs, params.PropertyPrefix, limit, config.MaxTextCharacters)
			*spec.target = properties
			if wasTruncated {
				truncated = append(truncated, section)
			}
			continue
		}
		switch section {
		case sectionRuntime:
			output.Runtime = &RuntimeInfo{
				JavaVersion:  sanitizeText(environment.Runtime.JavaVersion, config.MaxTextCharacters),
				JavaHome:     sanitizeText(environment.Runtime.JavaHome, config.MaxTextCharacters),
				ScalaVersion: sanitizeText(environment.Runtime.ScalaVersion, config.MaxTextCharacters),
			}
		case sectionResourceProfiles:
			output.ResourceProfiles = selectResourceProfiles(environment.ResourceProfiles)
		}
	}
	output.TruncatedSections = truncated
	return marshalJSON(output)
}

func resolveSections(sections []string) (map[string]bool, error) {
	requested := make(map[string]bool, len(sectionOrder))
	if len(sections) == 0 {
		for _, section := range defaultSections {
			requested[section] = true
		}
		return requested, nil
	}
	for _, section := range sections {
		if requested[section] {
			return nil, errors.Errorf("parameter 'sections' contains the duplicate section %q; remove the duplicate and retry", section)
		}
		requested[section] = true
	}
	return requested, nil
}

// propertySection binds an output slice to its source property pairs.
type propertySection struct {
	target *[]Property
	pairs  []sparkhistoryclient.PropertyPair
}

func selectProperties(pairs []sparkhistoryclient.PropertyPair, prefix string, limit, maxText int) ([]Property, bool) {
	matching := make([]Property, 0, len(pairs))
	for _, pair := range pairs {
		if prefix != "" && !strings.HasPrefix(pair.Name, prefix) {
			continue
		}
		matching = append(matching, sanitizeProperty(pair, maxText))
	}
	sort.SliceStable(matching, func(i, j int) bool {
		return matching[i].Name < matching[j].Name
	})
	if len(matching) > limit {
		return matching[:limit], true
	}
	return matching, false
}

func selectResourceProfiles(profiles []sparkhistoryclient.ResourceProfileInfo) []ResourceProfile {
	sorted := append([]sparkhistoryclient.ResourceProfileInfo(nil), profiles...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].ID < sorted[j].ID
	})
	result := make([]ResourceProfile, 0, len(sorted))
	for _, profile := range sorted {
		result = append(result, sanitizeResourceProfile(profile))
	}
	return result
}

// NewEnvironmentTool creates a new EnvironmentTool.
func NewEnvironmentTool(ctx context.Context, configs Configs) (*EnvironmentTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	environmentTool := &EnvironmentTool{baseTool: base}
	description := environmentDescription + "\n" + diagnosisGuidance + "\n" + comparisonGuidance
	invokable, err := utils.InferTool(toolNameEnvironment, description, environmentTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_environment")
	}
	environmentTool.InvokableTool = invokable
	return environmentTool, nil
}
