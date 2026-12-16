package sparkhistory

import (
	"context"
	"sort"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/goccy/go-json"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/filter"
)

const jobDescription = `
** General Purpose **
It lists Spark jobs for an application, or returns one job when 'jobID' is
provided.

** Inputs **
- instance (required): configured SHS instance.
- applicationID (required): exact Spark application ID.
- attemptID: optional application attempt ID.
- jobID: numeric job ID for detail; zero is valid. Do not combine it with
  status/filter/limit.
- status: list-only native status: running, succeeded, failed or unknown.
- filter: list-only JSON selector or RE2 filter on normalized jobs.
- limit: list-only result cap, default 100, maximum 1000.

** Output **
List calls return 'jobs' (job ID ascending) and 'meta'. Detail calls return
'job'. Counters include completed, skipped, failed and killed tasks plus the
killed-task summary. An unknown job ID returns an actionable hint instead of an
empty success.

** Diagnosis guidance **
Use jobs to locate failed or slow work, then list stages and diagnose the
relevant stage attempt. A job status of succeeded does not by itself prove that
a stage attempt did not fail earlier; stage attempts retain their own status.
`

// JobParams is the list/detail input for sparkhistory_job.
type JobParams struct {
	Instance      string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID     string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	JobID         *int64 `json:"jobID,omitempty" validate:"omitempty,gte=0" jsonschema:"(optional) Numeric job ID for detail; zero is valid."`
	Status        string `json:"status,omitempty" validate:"omitempty,oneof=running succeeded failed unknown" jsonschema:"(optional) List-only native job status."`
	Filter        string `json:"filter,omitempty" validate:"omitempty,max=4096" jsonschema:"(optional) List-only JSON selector or RE2 filter."`
	Limit         int    `json:"limit,omitempty" validate:"omitempty,gte=1,lte=1000" jsonschema:"(optional) List-only result cap, default 100."`
}

// JobTool implements sparkhistory_job.
type JobTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke returns a job detail or a filtered, bounded job list.
func (t *JobTool) Invoke(ctx context.Context, params *JobParams) (string, error) {
	if err := validateParams(params); err != nil {
		return "", err
	}
	if err := validateApplicationRefParams(params.ApplicationID, params.AttemptID); err != nil {
		return "", err
	}
	if params.JobID != nil && (params.Status != "" || params.Filter != "" || params.Limit != 0) {
		return "", errors.New("parameter 'jobID' cannot be combined with the list-only parameters 'status', 'filter' or 'limit'; remove them and retry")
	}

	client, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}
	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	config := t.config(params.Instance)

	if params.JobID != nil {
		job, err := client.GetJob(ctx, ref, *params.JobID)
		if err != nil {
			if sparkhistoryclient.IsHTTPStatus(err, 404) {
				return "", jobNotFoundError(params.ApplicationID, formatInt64(*params.JobID))
			}
			return "", errors.Wrap(err, "failed to get Spark job")
		}
		output := normalizeJob(job, config.MaxTextCharacters)
		return marshalJSON(JobToolOutput{Job: &output})
	}

	matcher, err := filter.CompileMatcher(params.Filter)
	if err != nil {
		return "", errors.Wrap(err, "error when compiling filter")
	}
	limit := params.Limit
	if limit == 0 {
		limit = 100
	}

	jobs, err := client.ListJobs(ctx, ref, params.Status)
	if err != nil {
		return "", errors.Wrap(err, "failed to list Spark jobs")
	}
	sort.SliceStable(jobs, func(i, j int) bool {
		return jobs[i].JobID < jobs[j].JobID
	})

	matched := make([]JobOutput, 0, len(jobs))
	for _, job := range jobs {
		normalized := normalizeJob(job, config.MaxTextCharacters)
		raw, marshalErr := json.Marshal(normalized)
		if marshalErr != nil {
			return "", errors.Wrap(marshalErr, "failed to marshal job")
		}
		if !matcher.MatchJSON(raw) {
			continue
		}
		matched = append(matched, normalized)
	}

	returned := matched
	resultsOmitted := 0
	if len(returned) > limit {
		resultsOmitted = len(returned) - limit
		returned = returned[:limit]
	}

	note := ""
	if resultsOmitted > 0 {
		note = "matched jobs are omitted by the limit; narrow with status or a filter, or request a specific jobID."
	}
	output := JobToolOutput{
		Jobs: returned,
		Meta: &ListMeta{
			Scanned:        len(jobs),
			Matched:        len(matched),
			Returned:       len(returned),
			ResultsOmitted: resultsOmitted,
			Note:           note,
		},
	}
	return marshalJSON(output)
}

// NewJobTool creates a new JobTool.
func NewJobTool(ctx context.Context, configs Configs) (*JobTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	jobTool := &JobTool{baseTool: base}
	description := jobDescription + "\n" + discoveryGuidance + "\n" + diagnosisGuidance
	invokable, err := utils.InferTool(toolNameJob, description, jobTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_job")
	}
	jobTool.InvokableTool = invokable
	return jobTool, nil
}
