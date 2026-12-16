package sparkhistory

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/goccy/go-json"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/filter"
)

const applicationListDescription = `
** General Purpose **
It lists Spark applications retained by a Spark History Server instance, with
newest first, application IDs, names, status, attempt count and the latest
attempt.

** Inputs **
- instance (required): configured SHS instance.
- status: SHS application status, 'completed' or 'running'.
- minDate/maxDate: earliest/latest attempt start, YYYY-MM-DD or RFC3339.
- minEndDate/maxEndDate: earliest/latest completed-attempt end date.
- applicationID: exact application ID, applied locally.
- name: case-insensitive application-name substring, applied locally.
- filter: JSON selector or RE2 filter on normalized applications.
- limit: returned applications, default 20, maximum 200.
- scanLimit: applications scanned from SHS, default 500, maximum 5000.

** Output **
It returns JSON with 'applications', 'meta' (scanned/matched/returned/
resultsOmitted/note) and 'scanLimitReached'. Application status is
running/completed/unknown, not success/failure; inspect jobs, stages or SQL
executions for failure evidence.

** Discovery guidance **
Application names are not unique: duplicates remain distinct by ID. This
endpoint has no offset paging, so narrow dates/name/status or describe an exact
ID instead of expecting a page token. A reached scan limit means results may be
incomplete, not that no older application exists.
`

const applicationDescribeDescription = `
** General Purpose **
It describes one Spark application by exact ID: all attempts, the selected
attempt, Spark versions, owner, timing, resource requests and an aggregate
executor resource summary.

** Inputs **
- instance (required): configured SHS instance.
- applicationID (required): exact Spark application ID, not its display name.
- attemptID: optional application attempt ID; omit to select the newest attempt.

** Output **
It returns JSON with 'application', 'attempts' (newest first),
'selectedAttempt' and 'resourceSummary'. The driver is reported separately and
excluded from executor aggregates. Active executor memory sums Spark storage
memory (maxMemory), not configured container memory; use
sparkhistory_environment for configured executor memory.

** Semantics **
An application attempt exposes 'completed', not success. Completed does not
mean succeeded: use jobs, stages, tasks or SQL executions. An unknown ID returns
close ID/name candidates when available; retry with an exact ID from
sparkhistory_application_list.
`

// ApplicationListParams filters application discovery.
type ApplicationListParams struct {
	Instance      string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	Status        string `json:"status,omitempty" validate:"omitempty,oneof=completed running" jsonschema:"(optional) SHS application status."`
	MinDate       string `json:"minDate,omitempty" validate:"omitempty,max=64" jsonschema:"(optional) Earliest attempt start: YYYY-MM-DD or RFC3339."`
	MaxDate       string `json:"maxDate,omitempty" validate:"omitempty,max=64" jsonschema:"(optional) Latest attempt start: YYYY-MM-DD or RFC3339."`
	MinEndDate    string `json:"minEndDate,omitempty" validate:"omitempty,max=64" jsonschema:"(optional) Earliest completed-attempt end date."`
	MaxEndDate    string `json:"maxEndDate,omitempty" validate:"omitempty,max=64" jsonschema:"(optional) Latest completed-attempt end date."`
	ApplicationID string `json:"applicationID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Exact application ID, applied locally."`
	Name          string `json:"name,omitempty" validate:"omitempty,max=512" jsonschema:"(optional) Case-insensitive application-name substring, applied locally."`
	Filter        string `json:"filter,omitempty" validate:"omitempty,max=4096" jsonschema:"(optional) JSON selector or RE2 filter on normalized applications."`
	Limit         int    `json:"limit,omitempty" validate:"omitempty,gte=1,lte=200" jsonschema:"(optional) Returned applications, default 20."`
	ScanLimit     int    `json:"scanLimit,omitempty" validate:"omitempty,gte=1,lte=5000" jsonschema:"(optional) Maximum applications scanned from SHS, default 500."`
}

// ApplicationListTool implements sparkhistory_application_list.
type ApplicationListTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke lists applications with native filters then local ID/name/filter/limit.
func (t *ApplicationListTool) Invoke(ctx context.Context, params *ApplicationListParams) (string, error) {
	if err := validateParams(params); err != nil {
		return "", err
	}
	if err := validateApplicationDates(params.MinDate, params.MaxDate, params.MinEndDate, params.MaxEndDate); err != nil {
		return "", err
	}
	matcher, err := filter.CompileMatcher(params.Filter)
	if err != nil {
		return "", errors.Wrap(err, "error when compiling filter")
	}
	client, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}

	limit := params.Limit
	if limit == 0 {
		limit = 20
	}
	scanLimit := params.ScanLimit
	if scanLimit == 0 {
		scanLimit = 500
	}

	apps, err := client.ListApplications(ctx, sparkhistoryclient.ApplicationQuery{
		Status:     params.Status,
		MinDate:    params.MinDate,
		MaxDate:    params.MaxDate,
		MinEndDate: params.MinEndDate,
		MaxEndDate: params.MaxEndDate,
		Limit:      scanLimit,
	})
	if err != nil {
		return "", errors.Wrap(err, "failed to list Spark applications")
	}

	sortApplications(apps)
	nameFilter := strings.ToLower(params.Name)

	matched := make([]ApplicationSummary, 0, len(apps))
	for _, app := range apps {
		if params.ApplicationID != "" && app.ID != params.ApplicationID {
			continue
		}
		if nameFilter != "" && !strings.Contains(strings.ToLower(app.Name), nameFilter) {
			continue
		}
		summary := normalizeApplication(app)
		raw, marshalErr := json.Marshal(summary)
		if marshalErr != nil {
			return "", errors.Wrap(marshalErr, "failed to marshal application")
		}
		if !matcher.MatchJSON(raw) {
			continue
		}
		matched = append(matched, summary)
	}

	returned := matched
	resultsOmitted := 0
	if len(returned) > limit {
		resultsOmitted = len(returned) - limit
		returned = returned[:limit]
	}

	scanLimitReached := len(apps) == scanLimit
	note := applicationListNote(resultsOmitted, scanLimitReached, scanLimit)

	output := ApplicationListOutput{
		Applications: returned,
		Meta: ListMeta{
			Scanned:        len(apps),
			Matched:        len(matched),
			Returned:       len(returned),
			ResultsOmitted: resultsOmitted,
			Note:           note,
		},
		ScanLimitReached: scanLimitReached,
	}
	return marshalJSON(output)
}

// ApplicationDescribeParams selects one application and optional attempt.
type ApplicationDescribeParams struct {
	Instance      string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID     string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
}

// ApplicationDescribeTool implements sparkhistory_application_describe.
type ApplicationDescribeTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke describes one application and aggregates executor resources.
func (t *ApplicationDescribeTool) Invoke(ctx context.Context, params *ApplicationDescribeParams) (string, error) {
	if err := validateParams(params); err != nil {
		return "", err
	}
	if err := validateApplicationRefParams(params.ApplicationID, params.AttemptID); err != nil {
		return "", err
	}
	client, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}

	app, err := client.GetApplication(ctx, params.ApplicationID)
	if err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			return "", applicationNotFoundError(ctx, client, params.ApplicationID)
		}
		return "", errors.Wrap(err, "failed to get Spark application")
	}

	sorted := sortAttempts(app.Attempts)
	attempts := make([]ApplicationAttemptOutput, 0, len(sorted))
	for _, attempt := range sorted {
		attempts = append(attempts, normalizeAttempt(attempt))
	}

	selected, err := selectAttempt(params.ApplicationID, params.AttemptID, sorted)
	if err != nil {
		return "", err
	}

	ref := sparkhistoryclient.ApplicationRef{ApplicationID: app.ID}
	if selected != nil {
		ref.AttemptID = selected.AttemptID
	}
	executors, err := client.ListExecutors(ctx, ref, false)
	if err != nil {
		return "", errors.Wrap(err, "failed to list Spark executors for the application resource summary")
	}

	output := ApplicationDescribeOutput{
		Application:     normalizeApplication(app),
		Attempts:        attempts,
		SelectedAttempt: selected,
		ResourceSummary: summarizeExecutors(executors, t.config(params.Instance).MaxTextCharacters),
	}
	return marshalJSON(output)
}

// NewApplicationListTool creates a new ApplicationListTool.
func NewApplicationListTool(ctx context.Context, configs Configs) (*ApplicationListTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	applicationListTool := &ApplicationListTool{baseTool: base}
	invokable, err := utils.InferTool(toolNameApplicationList,
		applicationListDescription+"\n"+discoveryGuidance, applicationListTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_application_list")
	}
	applicationListTool.InvokableTool = invokable
	return applicationListTool, nil
}

// NewApplicationDescribeTool creates a new ApplicationDescribeTool.
func NewApplicationDescribeTool(ctx context.Context, configs Configs) (*ApplicationDescribeTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	applicationDescribeTool := &ApplicationDescribeTool{baseTool: base}
	description := applicationDescribeDescription + "\n" + discoveryGuidance + "\n" + comparisonGuidance
	invokable, err := utils.InferTool(toolNameApplicationDescribe, description, applicationDescribeTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_application_describe")
	}
	applicationDescribeTool.InvokableTool = invokable
	return applicationDescribeTool, nil
}

func validateApplicationRefParams(applicationID, attemptID string) error {
	if err := sparkhistoryclient.ValidateIdentifier("applicationID", applicationID, true); err != nil {
		return err
	}
	return sparkhistoryclient.ValidateIdentifier("attemptID", attemptID, false)
}

func validateApplicationDates(minDate, maxDate, minEndDate, maxEndDate string) error {
	for _, dateParam := range []struct {
		name  string
		value string
	}{
		{name: "minDate", value: minDate},
		{name: "maxDate", value: maxDate},
		{name: "minEndDate", value: minEndDate},
		{name: "maxEndDate", value: maxEndDate},
	} {
		if _, err := sparkhistoryclient.FormatDateParam(dateParam.value); err != nil {
			return errors.Wrapf(err, "parameter '%s' is invalid", dateParam.name)
		}
	}
	if err := validateDatePair("minDate", minDate, "maxDate", maxDate); err != nil {
		return err
	}
	return validateDatePair("minEndDate", minEndDate, "maxEndDate", maxEndDate)
}

func validateDatePair(minName, minValue, maxName, maxValue string) error {
	if minValue == "" || maxValue == "" {
		return nil
	}
	minimum, err := parseDateValue(minValue)
	if err != nil {
		return errors.Wrapf(err, "parameter '%s' is invalid", minName)
	}
	maximum, err := parseDateValue(maxValue)
	if err != nil {
		return errors.Wrapf(err, "parameter '%s' is invalid", maxName)
	}
	if minimum.After(maximum) {
		return errors.Errorf("parameter '%s' must not be after '%s'", minName, maxName)
	}
	return nil
}

func parseDateValue(value string) (time.Time, error) {
	if parsed, err := time.Parse("2006-01-02", value); err == nil {
		return parsed, nil
	}
	return time.Parse(time.RFC3339Nano, value)
}

func sortApplications(apps []sparkhistoryclient.ApplicationInfo) {
	sort.SliceStable(apps, func(i, j int) bool {
		left, right := latestStart(apps[i]), latestStart(apps[j])
		if !left.Equal(right) {
			return left.After(right)
		}
		return apps[i].ID < apps[j].ID
	})
}

func latestStart(app sparkhistoryclient.ApplicationInfo) time.Time {
	var latest time.Time
	for _, attempt := range app.Attempts {
		start := attempt.StartTime.Time
		if start.After(latest) {
			latest = start
		}
	}
	return latest
}

func selectAttempt(applicationID, attemptID string, attempts []sparkhistoryclient.ApplicationAttemptInfo) (*ApplicationAttemptOutput, error) {
	if attemptID == "" {
		if len(attempts) == 0 {
			return nil, nil
		}
		selected := normalizeAttempt(attempts[0])
		return &selected, nil
	}

	for _, attempt := range attempts {
		if attempt.AttemptID == attemptID {
			selected := normalizeAttempt(attempt)
			return &selected, nil
		}
	}

	valid := make([]string, 0, len(attempts))
	for _, attempt := range attempts {
		valid = append(valid, attempt.AttemptID)
		if len(valid) == 20 {
			break
		}
	}
	if len(valid) == 0 {
		return nil, errors.Errorf(
			"application attempt %q not found for application %q: no attempts are retained. Call sparkhistory_application_list and retry with a retained application.",
			attemptID, applicationID,
		)
	}
	return nil, errors.Errorf(
		"application attempt %q not found for application %q. Valid attempt IDs: %s. Omit attemptID to select the newest attempt.",
		attemptID, applicationID, strings.Join(valid, ", "),
	)
}

func applicationListNote(resultsOmitted int, scanLimitReached bool, scanLimit int) string {
	parts := make([]string, 0, 2)
	if resultsOmitted > 0 {
		parts = append(parts, fmt.Sprintf(
			"%d matched applications are omitted by the local limit; applications have no offset paging, so narrow dates/name/status or describe an exact application ID.",
			resultsOmitted,
		))
	}
	if scanLimitReached {
		parts = append(parts, fmt.Sprintf(
			"The scan limit of %d applications was reached; results may be incomplete and older applications may exist.",
			scanLimit,
		))
	}
	return strings.Join(parts, " ")
}
