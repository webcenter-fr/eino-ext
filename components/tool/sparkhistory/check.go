package sparkhistory

import (
	"context"
	"fmt"

	"emperror.dev/errors"
	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
	"github.com/webcenter-fr/eino-ext/libs/toolkit/checkup"
)

// componentNames lists every registered tool in stable order.
var componentNames = []string{
	toolNameInstanceList,
	toolNameApplicationList,
	toolNameApplicationDescribe,
	toolNameJob,
	toolNameStageList,
	toolNameStageDiagnose,
	toolNameTaskList,
	toolNameExecutorList,
	toolNameSQLList,
	toolNameSQLDescribe,
	toolNameEnvironment,
	toolNameStreaming,
}

// Check probes every configured Spark History Server instance with read-only
// list-to-detail calls. Absent applications, stages, SQL executions and
// DStreams data are reported as "limited"; transport and auth failures as
// "error".
func Check(ctx context.Context, configs Configs) checkup.Results {
	if len(configs) == 0 {
		return checkup.Results{{
			Component: toolNameInstanceList,
			Status:    checkup.StatusError,
			Error:     "no Spark History Server instances configured",
		}}
	}

	var all checkup.Results
	for _, instance := range configs.GetInstanceNames() {
		instanceCtx, cancel := context.WithTimeout(ctx, sparkHistoryCheckTimeout)
		base, err := newBaseTool(instanceCtx, Configs{instance: configs.GetConfig(instance)})
		if err != nil {
			all = append(all, instanceErrorResults(instance, err)...)
			cancel()
			continue
		}
		client, err := base.client(instance)
		if err != nil {
			all = append(all, instanceErrorResults(instance, err)...)
			cancel()
			continue
		}
		all = append(all, probeInstance(instanceCtx, instance, client)...)
		cancel()
	}
	return all
}

func instanceErrorResults(instance string, err error) checkup.Results {
	results := make(checkup.Results, 0, len(componentNames))
	for _, name := range componentNames {
		results = append(results, checkup.Result{
			Component: name,
			Instance:  instance,
			Status:    checkup.StatusError,
			Error:     err.Error(),
		})
	}
	return results
}

func okResult(component, instance, message string) checkup.Result {
	return checkup.Result{Component: component, Instance: instance, Status: checkup.StatusOK, Message: message}
}

func limitedResult(component, instance, message string) checkup.Result {
	return checkup.Result{Component: component, Instance: instance, Status: checkup.StatusLimited, Message: message}
}

func errorResult(component, instance string, err error) checkup.Result {
	return checkup.Result{Component: component, Instance: instance, Status: checkup.StatusError, Error: err.Error()}
}

func notFoundOrError(component, instance string, err error, limitedMessage string) checkup.Result {
	if sparkhistoryclient.IsHTTPStatus(err, 404) {
		return limitedResult(component, instance, limitedMessage)
	}
	return errorResult(component, instance, err)
}

func probeInstance(ctx context.Context, instance string, client sparkhistoryclient.API) checkup.Results {
	results := checkup.Results{okResult(toolNameInstanceList, instance, "instance configured")}

	if _, err := client.Version(ctx); err != nil {
		wrapped := errors.Wrap(err, "failed to read the Spark History Server version")
		for _, name := range componentNames[1:] {
			results = append(results, errorResult(name, instance, wrapped))
		}
		return results
	}

	apps, err := client.ListApplications(ctx, sparkhistoryclient.ApplicationQuery{Limit: 1})
	if err != nil {
		wrapped := errors.Wrap(err, "failed to list applications")
		for _, name := range componentNames[1:] {
			results = append(results, errorResult(name, instance, wrapped))
		}
		return results
	}
	if len(apps) == 0 {
		results = append(results, limitedResult(toolNameApplicationList, instance, "no applications are retained by this Spark History Server"))
		for _, name := range componentNames[2:] {
			results = append(results, limitedResult(name, instance, "no application is available to probe"))
		}
		return results
	}

	app := apps[0]
	results = append(results, okResult(toolNameApplicationList, instance, fmt.Sprintf("application %s is reachable", app.ID)))

	ref := sparkhistoryclient.ApplicationRef{ApplicationID: app.ID}
	if len(app.Attempts) > 0 {
		ref.AttemptID = app.Attempts[len(app.Attempts)-1].AttemptID
	}

	results = append(results, probeApplicationDescribe(ctx, instance, client, ref))
	results = append(results, probeJobs(ctx, instance, client, ref))
	probeStages(ctx, instance, client, ref, &results)
	results = append(results, probeExecutors(ctx, instance, client, ref))
	probeSQL(ctx, instance, client, ref, &results)
	results = append(results, probeEnvironment(ctx, instance, client, ref))
	results = append(results, probeStreaming(ctx, instance, client, ref))
	return results
}

func probeApplicationDescribe(ctx context.Context, instance string, client sparkhistoryclient.API, ref sparkhistoryclient.ApplicationRef) checkup.Result {
	if _, err := client.GetApplication(ctx, ref.ApplicationID); err != nil {
		return notFoundOrError(toolNameApplicationDescribe, instance, err, "application detail is not retained")
	}
	return okResult(toolNameApplicationDescribe, instance, "application detail is reachable")
}

func probeJobs(ctx context.Context, instance string, client sparkhistoryclient.API, ref sparkhistoryclient.ApplicationRef) checkup.Result {
	jobs, err := client.ListJobs(ctx, ref, "")
	if err != nil {
		return notFoundOrError(toolNameJob, instance, err, "no jobs are retained for this application")
	}
	return okResult(toolNameJob, instance, fmt.Sprintf("%d jobs are retained", len(jobs)))
}

func probeStages(ctx context.Context, instance string, client sparkhistoryclient.API, ref sparkhistoryclient.ApplicationRef, results *checkup.Results) int64 {
	stages, err := client.ListStages(ctx, ref, sparkhistoryclient.StageQuery{})
	if err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			*results = append(*results, limitedResult(toolNameStageList, instance, "no stages are retained for this application"))
			*results = append(*results, limitedResult(toolNameStageDiagnose, instance, "no stage is available to diagnose"))
			*results = append(*results, limitedResult(toolNameTaskList, instance, "no stage is available to page tasks for"))
			return 0
		}
		*results = append(*results, errorResult(toolNameStageList, instance, err))
		*results = append(*results, errorResult(toolNameStageDiagnose, instance, errors.Wrap(err, "stage list failed")))
		*results = append(*results, errorResult(toolNameTaskList, instance, errors.Wrap(err, "stage list failed")))
		return 0
	}
	if len(stages) == 0 {
		*results = append(*results, limitedResult(toolNameStageList, instance, "no stages are retained for this application"))
		*results = append(*results, limitedResult(toolNameStageDiagnose, instance, "no stage is available to diagnose"))
		*results = append(*results, limitedResult(toolNameTaskList, instance, "no stage is available to page tasks for"))
		return 0
	}

	stage := stages[0]
	stageListResult := okResult(toolNameStageList, instance, fmt.Sprintf("%d stage attempts are retained", len(stages)))
	stageID := stage.StageID
	if _, err := client.ListStages(ctx, ref, sparkhistoryclient.StageQuery{StageID: &stageID}); err != nil {
		stageListResult = notFoundOrError(toolNameStageList, instance, err, "stage detail is not retained")
	}
	*results = append(*results, stageListResult)

	if _, err := client.GetStageAttempt(ctx, ref, stage.StageID, stage.AttemptID, true, defaultQuantilesParam); err != nil {
		*results = append(*results, notFoundOrError(toolNameStageDiagnose, instance, err, "stage attempt detail is not retained"))
	} else {
		*results = append(*results, okResult(toolNameStageDiagnose, instance, fmt.Sprintf("stage %d attempt %d is reachable", stage.StageID, stage.AttemptID)))
	}

	tasks, err := client.ListTasks(ctx, ref, stage.StageID, stage.AttemptID, sparkhistoryclient.TaskQuery{Offset: 0, Length: 1})
	if err != nil {
		*results = append(*results, notFoundOrError(toolNameTaskList, instance, err, "no tasks are retained for the first stage attempt"))
	} else {
		*results = append(*results, okResult(toolNameTaskList, instance, fmt.Sprintf("%d task row(s) returned for the first stage attempt", len(tasks))))
	}
	return stage.StageID
}

func probeExecutors(ctx context.Context, instance string, client sparkhistoryclient.API, ref sparkhistoryclient.ApplicationRef) checkup.Result {
	active, err := client.ListExecutors(ctx, ref, true)
	if err != nil {
		return notFoundOrError(toolNameExecutorList, instance, err, "no active executors are retained")
	}
	if _, err := client.ListExecutors(ctx, ref, false); err != nil {
		return notFoundOrError(toolNameExecutorList, instance, err, "no executors are retained")
	}
	return okResult(toolNameExecutorList, instance, fmt.Sprintf("%d active executors are retained", len(active)))
}

func probeSQL(ctx context.Context, instance string, client sparkhistoryclient.API, ref sparkhistoryclient.ApplicationRef, results *checkup.Results) int64 {
	executions, err := client.ListSQLExecutions(ctx, ref, sparkhistoryclient.SQLQuery{Offset: 0, Length: 1})
	if err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			*results = append(*results, limitedResult(toolNameSQLList, instance, "no SQL executions are retained for this application"))
			*results = append(*results, limitedResult(toolNameSQLDescribe, instance, "no SQL execution is available to describe"))
			return 0
		}
		*results = append(*results, errorResult(toolNameSQLList, instance, err))
		*results = append(*results, errorResult(toolNameSQLDescribe, instance, errors.Wrap(err, "SQL list failed")))
		return 0
	}
	if len(executions) == 0 {
		*results = append(*results, limitedResult(toolNameSQLList, instance, "no SQL executions are retained for this application"))
		*results = append(*results, limitedResult(toolNameSQLDescribe, instance, "no SQL execution is available to describe"))
		return 0
	}

	execution := executions[0]
	if _, err := client.GetSQLExecution(ctx, ref, execution.ID, false, false); err != nil {
		*results = append(*results, notFoundOrError(toolNameSQLList, instance, err, "SQL execution detail is not retained"))
	} else {
		*results = append(*results, okResult(toolNameSQLList, instance, fmt.Sprintf("%d SQL executions are retained", len(executions))))
	}

	if _, err := client.GetSQLExecution(ctx, ref, execution.ID, true, true); err != nil {
		*results = append(*results, notFoundOrError(toolNameSQLDescribe, instance, err, "SQL execution plan detail is not retained"))
	} else {
		*results = append(*results, okResult(toolNameSQLDescribe, instance, fmt.Sprintf("SQL execution %d plan is reachable", execution.ID)))
	}
	return execution.ID
}

func probeEnvironment(ctx context.Context, instance string, client sparkhistoryclient.API, ref sparkhistoryclient.ApplicationRef) checkup.Result {
	if _, err := client.GetEnvironment(ctx, ref); err != nil {
		return notFoundOrError(toolNameEnvironment, instance, err, "no environment is retained for this application")
	}
	return okResult(toolNameEnvironment, instance, "environment is reachable")
}

func probeStreaming(ctx context.Context, instance string, client sparkhistoryclient.API, ref sparkhistoryclient.ApplicationRef) checkup.Result {
	unavailable := 0
	if _, err := client.GetStreamingStatistics(ctx, ref); err != nil {
		if !sparkhistoryclient.IsHTTPStatus(err, 404) {
			return errorResult(toolNameStreaming, instance, err)
		}
		unavailable++
	}
	if _, err := client.ListStreamingBatches(ctx, ref, ""); err != nil {
		if !sparkhistoryclient.IsHTTPStatus(err, 404) {
			return errorResult(toolNameStreaming, instance, err)
		}
		unavailable++
	}
	if _, err := client.ListStreamingReceivers(ctx, ref); err != nil {
		if !sparkhistoryclient.IsHTTPStatus(err, 404) {
			return errorResult(toolNameStreaming, instance, err)
		}
		unavailable++
	}

	if unavailable == 3 {
		return limitedResult(toolNameStreaming, instance, "this application exposes no DStreams endpoint; Structured Streaming uses SQL, jobs and stages")
	}
	return okResult(toolNameStreaming, instance, "DStreams endpoints are reachable")
}
