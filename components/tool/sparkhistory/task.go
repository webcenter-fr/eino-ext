package sparkhistory

import (
	"context"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

const taskListDescription = `
** General Purpose **
It returns one SHS-sorted and SHS-filtered page of tasks for a stage attempt,
plus a next offset when the page is full.

** Inputs **
- instance, applicationID, attemptID: application reference.
- stageID (required) and stageAttemptID (required): numeric stage attempt IDs;
  zero is valid.
- offset: zero-based task offset, default 0.
- length: page length, default 20, maximum 100.
- sortBy: 'ID', 'runtime' or '-runtime'; default 'ID'.
- status: running, success, killed, failed or unknown.

** Output **
It returns 'tasks' in SHS order with task metrics, 'offset', 'length',
'returned' and 'nextOffset' when the page is full. SHS provides no total count:
a full final page may yield one empty subsequent page, and an offset past the
end returns an empty successful page. Follow 'nextOffset' autonomously until no
offset is returned or you have enough evidence.

** Diagnosis guidance **
Prefer '-runtime' to find stragglers and 'status=failed' to inspect failure
messages. Task metrics use explicit units; shuffle read bytes are remote plus
local reads. A single task page is not a stage diagnosis: use
sparkhistory_stage_diagnose for distributions and ratios.
`

// TaskListParams pages tasks for a stage attempt.
type TaskListParams struct {
	Instance       string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID  string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID      string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	StageID        *int64 `json:"stageID" validate:"required,gte=0" jsonschema:"(required) Numeric stage ID; zero is valid."`
	StageAttemptID *int64 `json:"stageAttemptID" validate:"required,gte=0" jsonschema:"(required) Numeric stage attempt ID; zero is valid."`
	Offset         int    `json:"offset,omitempty" validate:"omitempty,gte=0" jsonschema:"(optional) Zero-based task offset, default 0."`
	Length         int    `json:"length,omitempty" validate:"omitempty,gte=1,lte=100" jsonschema:"(optional) Page length, default 20."`
	SortBy         string `json:"sortBy,omitempty" validate:"omitempty,oneof=ID runtime -runtime" jsonschema:"(optional) SHS sort: ID, runtime, or -runtime; default ID."`
	Status         string `json:"status,omitempty" validate:"omitempty,oneof=running success killed failed unknown" jsonschema:"(optional) Native task status."`
}

// TaskListTool implements sparkhistory_task_list.
type TaskListTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke returns one bounded, normalized task page.
func (t *TaskListTool) Invoke(ctx context.Context, params *TaskListParams) (string, error) {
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

	length := params.Length
	if length == 0 {
		length = 20
	}
	sortBy := params.SortBy
	if sortBy == "" {
		sortBy = "ID"
	}
	stageID, stageAttemptID := *params.StageID, *params.StageAttemptID

	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	tasks, err := client.ListTasks(ctx, ref, stageID, stageAttemptID, sparkhistoryclient.TaskQuery{
		Offset: params.Offset,
		Length: length,
		SortBy: sortBy,
		Status: params.Status,
	})
	if err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			return "", taskPageNotFoundError(params.ApplicationID, formatInt64(stageID), formatInt64(stageAttemptID))
		}
		return "", errors.Wrap(err, "failed to list Spark tasks")
	}

	config := t.config(params.Instance)
	output := TaskListOutput{
		Tasks:    make([]TaskOutput, 0, len(tasks)),
		Offset:   params.Offset,
		Length:   length,
		Returned: len(tasks),
	}
	for _, task := range tasks {
		output.Tasks = append(output.Tasks, normalizeTask(task, config.MaxTextCharacters))
	}

	if len(tasks) == length {
		next := params.Offset + len(tasks)
		output.NextOffset = &next
		output.Note = "The page is full. Call again with nextOffset to continue; SHS provides no total count, so one empty final page is possible."
	}
	return marshalJSON(output)
}

// NewTaskListTool creates a new TaskListTool.
func NewTaskListTool(ctx context.Context, configs Configs) (*TaskListTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	taskListTool := &TaskListTool{baseTool: base}
	description := taskListDescription + "\n" + diagnosisGuidance
	invokable, err := utils.InferTool(toolNameTaskList, description, taskListTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_task_list")
	}
	taskListTool.InvokableTool = invokable
	return taskListTool, nil
}
