package argocd

import (
	"context"
	"fmt"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/disaster37/goargocdclient/api"
	"github.com/goccy/go-json"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/toolutil"
)

const applicationDescribeDescription = `
** General Purpose **
It gets the details of a specific ArgoCD application.

** Output **
It returns a JSON object representing the ArgoCD application.
`

// ApplicationDescribeParams defines the parameters for describing an ArgoCD application.
type ApplicationDescribeParams struct {
	Instance            string   `json:"instance" validate:"required" jsonschema:"(required) The ArgoCD instance to connect to."`
	Name                string   `json:"name" validate:"required" jsonschema:"(required) The application name."`
	AppNamespace        string   `json:"appNamespace,omitempty" jsonschema:"(optional) Application namespace."`
	Project             string   `json:"project,omitempty" jsonschema:"(optional) Application project."`
	ExcludeFieldsOutput []string `json:"excludeFieldsOutput,omitempty" validate:"omitempty,dive,oneof=metadata spec status" jsonschema:"(optional) Fields to exclude: 'metadata', 'spec', 'status'."`
}

// ApplicationDescribeOutput is the structured output for an application describe.
type ApplicationDescribeOutput struct {
	Metadata *api.ObjectMeta        `json:"metadata,omitempty"`
	Spec     *api.ApplicationSpec   `json:"spec,omitempty"`
	Status   *api.ApplicationStatus `json:"status,omitempty"`
}

// ApplicationDescribeTool is an eino tool for describing ArgoCD applications.
type ApplicationDescribeTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke returns application details as JSON.
func (t *ApplicationDescribeTool) Invoke(ctx context.Context, params *ApplicationDescribeParams) (result string, err error) {
	if err := validateParams(params); err != nil {
		return "", err
	}

	c, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}

	app, err := c.Application().Get(params.Name, &api.ApplicationGetOptions{
		AppNamespace: params.AppNamespace,
		Project:      projectFilter(params.Project),
	})
	if err != nil {
		if api.IsNotFound(err) {
			return "", applicationNotFoundError(c, params)
		}
		return "", errors.Wrap(err, "failed to get application")
	}

	output := &ApplicationDescribeOutput{
		Metadata: &app.ObjectMeta,
		Spec:     &app.Spec,
		Status:   &app.Status,
	}

	if err := applyExcludes(params.ExcludeFieldsOutput, map[string]func(){
		"metadata": func() { output.Metadata = nil },
		"spec":     func() { output.Spec = nil },
		"status":   func() { output.Status = nil },
	}); err != nil {
		return "", err
	}

	data, err := json.Marshal(output)
	if err != nil {
		return "", errors.Wrap(err, "failed to marshal output")
	}

	return string(data), nil
}

// applicationNotFoundError enriches an ArgoCD 404 with close application names
// so the agent can retry without a discovery round-trip through the supervisor.
// The candidate search is a single unpaginated GET /api/v1/applications, bounded
// in time by the client timeout: goargocdclient.New defaults to 30s unless the
// configuration overrides it via goargocdclient.WithTimeout, and candidate
// extraction is capped at toolutil.MaxCandidates.
func applicationNotFoundError(c api.API, params *ApplicationDescribeParams) error {
	const hint = "Call argocd_application_list to discover the exact application name."

	resp, err := c.Application().List(&api.ApplicationListOptions{
		AppNamespace: params.AppNamespace,
		Project:      projectFilter(params.Project),
	})
	if err != nil {
		return toolutil.NotFoundWithCandidatesError(
			"ArgoCD application", params.Name, applicationScope(params), nil,
			"The candidate search failed.", hint,
		)
	}

	known := make([]string, 0, len(resp.Items))
	for _, item := range resp.Items {
		if item != nil && item.Name != "" {
			known = append(known, item.Name)
		}
	}

	if candidates := toolutil.CloseMatches(params.Name, known, toolutil.MaxCandidates); len(candidates) > 0 {
		return toolutil.NotFoundWithCandidatesError(
			"ArgoCD application", params.Name, applicationScope(params), candidates, "",
			"Retry with the exact name from this list; if several could match the intent, ask the user which one to use.",
		)
	}

	return toolutil.NotFoundWithCandidatesError(
		"ArgoCD application", params.Name, applicationScope(params), nil,
		fmt.Sprintf("No close match among %d applications.", len(known)), hint,
	)
}

// applicationScope locates the application lookup in an error message.
func applicationScope(params *ApplicationDescribeParams) string {
	scope := ""
	if params.Project != "" {
		scope = fmt.Sprintf(" in project %q", params.Project)
	}
	if params.AppNamespace != "" {
		scope += fmt.Sprintf(" in application namespace %q", params.AppNamespace)
	}
	return scope
}

// NewApplicationDescribeTool creates a new ApplicationDescribeTool.
func NewApplicationDescribeTool(ctx context.Context, configs Configs) (*ApplicationDescribeTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}

	describeTool := &ApplicationDescribeTool{baseTool: base}
	t, err := utils.InferTool("argocd_application_describe", fmt.Sprintf("%s\n%s", applicationDescribeDescription, describeOutputGuidance), describeTool.Invoke)
	if err != nil {
		return nil, err
	}
	describeTool.InvokableTool = t

	return describeTool, nil
}
