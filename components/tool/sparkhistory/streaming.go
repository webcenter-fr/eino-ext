package sparkhistory

import (
	"context"
	"sort"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

const streamingDescription = `
** General Purpose **
It returns one DStreams (legacy Spark Streaming) view for an application:
statistics, batches or receivers.

** Inputs **
- instance, applicationID, attemptID: application reference.
- view (required): statistics, batches or receivers.
- status: batch-only native status: completed, queued or processing.
- limit: batch/receiver result cap, default 50, maximum 500; ignored for
  statistics.

** Output **
It returns JSON with 'available', 'kind' (always 'dstreams'), 'view', optional
'statistics'/'batches'/'receivers', 'returned' and 'resultsOmitted'. Batches are
newest first; receivers are sorted by stream ID and keep the newest 20 event
rates per receiver, reporting 'eventRatesOmitted'.

** Availability and guidance **
The streaming endpoints are DStreams only. An application that exists but has
no DStreams endpoint returns 'available:false' with guidance: Structured
Streaming is diagnosed through SQL executions, jobs, stages and tasks. A missing
application remains a real not-found error. Empty batch/receiver lists are
available with zero rows.
`

const streamingUnavailableMessage = "This application exposes no DStreams endpoint. Structured Streaming has no DStreams statistics; use sparkhistory_sql_list, sparkhistory_sql_describe, sparkhistory_job, sparkhistory_stage_list and sparkhistory_stage_diagnose for Structured Streaming evidence."

// maxReceiverEventRates is the number of newest receiver rate samples kept.
const maxReceiverEventRates = 20

// StreamingParams selects the DStreams view.
type StreamingParams struct {
	Instance      string `json:"instance" validate:"required,max=128" jsonschema:"(required) Configured SHS instance name."`
	ApplicationID string `json:"applicationID" validate:"required,max=256" jsonschema:"(required) Exact Spark application ID."`
	AttemptID     string `json:"attemptID,omitempty" validate:"omitempty,max=256" jsonschema:"(optional) Application attempt ID."`
	View          string `json:"view" validate:"required,oneof=statistics batches receivers" jsonschema:"(required) DStreams view."`
	Status        string `json:"status,omitempty" validate:"omitempty,oneof=completed queued processing" jsonschema:"(optional) Batch-only native status."`
	Limit         int    `json:"limit,omitempty" validate:"omitempty,gte=1,lte=500" jsonschema:"(optional) Batch/receiver result cap, default 50."`
}

// StreamingTool implements sparkhistory_streaming.
type StreamingTool struct {
	*baseTool
	tool.InvokableTool
}

// Invoke returns the selected DStreams view.
func (t *StreamingTool) Invoke(ctx context.Context, params *StreamingParams) (string, error) {
	if err := validateParams(params); err != nil {
		return "", err
	}
	if err := validateApplicationRefParams(params.ApplicationID, params.AttemptID); err != nil {
		return "", err
	}
	if params.Status != "" && params.View != "batches" {
		return "", errors.New("parameter 'status' is only valid with view 'batches'; remove it and retry")
	}
	client, err := t.client(params.Instance)
	if err != nil {
		return "", err
	}

	ref := sparkhistoryclient.ApplicationRef{ApplicationID: params.ApplicationID, AttemptID: params.AttemptID}
	if _, err := client.GetApplication(ctx, params.ApplicationID); err != nil {
		if sparkhistoryclient.IsHTTPStatus(err, 404) {
			return "", applicationNotFoundError(ctx, client, params.ApplicationID)
		}
		return "", errors.Wrap(err, "failed to verify the Spark application before the streaming query")
	}

	limit := params.Limit
	if limit == 0 {
		limit = 50
	}
	config := t.config(params.Instance)
	output := StreamingOutput{Kind: "dstreams", View: params.View}

	switch params.View {
	case "statistics":
		statistics, err := client.GetStreamingStatistics(ctx, ref)
		if err != nil {
			if sparkhistoryclient.IsHTTPStatus(err, 404) {
				output.Message = streamingUnavailableMessage
				return marshalJSON(output)
			}
			return "", errors.Wrap(err, "failed to get Spark streaming statistics")
		}
		normalized := normalizeStreamingStatistics(statistics)
		output.Available = true
		output.Statistics = &normalized
		output.Returned = 1
		return marshalJSON(output)

	case "batches":
		batches, err := client.ListStreamingBatches(ctx, ref, params.Status)
		if err != nil {
			if sparkhistoryclient.IsHTTPStatus(err, 404) {
				output.Message = streamingUnavailableMessage
				return marshalJSON(output)
			}
			return "", errors.Wrap(err, "failed to list Spark streaming batches")
		}
		sort.SliceStable(batches, func(i, j int) bool {
			return batches[i].BatchID > batches[j].BatchID
		})
		all := make([]StreamingBatch, 0, len(batches))
		for _, batch := range batches {
			all = append(all, normalizeStreamingBatch(batch, config.MaxTextCharacters))
		}
		output.Available = true
		output.Batches, output.ResultsOmitted = limitSlice(all, limit)
		output.Returned = len(output.Batches)
		return marshalJSON(output)

	case "receivers":
		receivers, err := client.ListStreamingReceivers(ctx, ref)
		if err != nil {
			if sparkhistoryclient.IsHTTPStatus(err, 404) {
				output.Message = streamingUnavailableMessage
				return marshalJSON(output)
			}
			return "", errors.Wrap(err, "failed to list Spark streaming receivers")
		}
		sort.SliceStable(receivers, func(i, j int) bool {
			return receivers[i].StreamID < receivers[j].StreamID
		})
		all := make([]StreamingReceiver, 0, len(receivers))
		for _, receiver := range receivers {
			all = append(all, normalizeStreamingReceiver(receiver, config.MaxTextCharacters))
		}
		output.Available = true
		output.Receivers, output.ResultsOmitted = limitSlice(all, limit)
		output.Returned = len(output.Receivers)
		return marshalJSON(output)
	}

	return "", errors.Errorf("unsupported streaming view %q", params.View)
}

func limitSlice[T any](values []T, limit int) ([]T, int) {
	omitted := 0
	if len(values) > limit {
		omitted = len(values) - limit
		values = values[:limit]
	}
	return values, omitted
}

func normalizeStreamingStatistics(statistics sparkhistoryclient.StreamingStatistics) StreamingStatistics {
	return StreamingStatistics{
		StartTime:                   formatRequiredTimestamp(statistics.StartTime),
		BatchDurationMS:             statistics.BatchDuration,
		NumReceivers:                statistics.NumReceivers,
		NumActiveReceivers:          statistics.NumActiveReceivers,
		NumInactiveReceivers:        statistics.NumInactiveReceivers,
		NumTotalCompletedBatches:    statistics.NumTotalCompletedBatches,
		NumRetainedCompletedBatches: statistics.NumRetainedCompletedBatches,
		NumActiveBatches:            statistics.NumActiveBatches,
		NumProcessedRecords:         statistics.NumProcessedRecords,
		NumReceivedRecords:          statistics.NumReceivedRecords,
		AvgInputRate:                statistics.AvgInputRate,
		AvgSchedulingDelayMS:        statistics.AvgSchedulingDelay,
		AvgProcessingTimeMS:         statistics.AvgProcessingTime,
		AvgTotalDelayMS:             statistics.AvgTotalDelay,
	}
}

func normalizeStreamingBatch(batch sparkhistoryclient.StreamingBatchInfo, maxText int) StreamingBatch {
	return StreamingBatch{
		BatchID:               batch.BatchID,
		BatchTime:             formatRequiredTimestamp(batch.BatchTime),
		Status:                normalizeStatus(batch.Status),
		BatchDurationMS:       batch.BatchDuration,
		InputSize:             batch.InputSize,
		SchedulingDelayMS:     batch.SchedulingDelay,
		ProcessingTimeMS:      batch.ProcessingTime,
		TotalDelayMS:          batch.TotalDelay,
		NumActiveOutputOps:    batch.NumActiveOutputOps,
		NumCompletedOutputOps: batch.NumCompletedOutputOps,
		NumFailedOutputOps:    batch.NumFailedOutputOps,
		NumTotalOutputOps:     batch.NumTotalOutputOps,
		FirstFailureReason:    sanitizeText(batch.FirstFailureReason, maxText),
	}
}

func normalizeStreamingReceiver(receiver sparkhistoryclient.StreamingReceiverInfo, maxText int) StreamingReceiver {
	rates := append([]sparkhistoryclient.StreamingEventRate(nil), receiver.EventRates...)
	sort.SliceStable(rates, func(i, j int) bool {
		return rates[i].BatchTime > rates[j].BatchTime
	})
	omitted := 0
	if len(rates) > maxReceiverEventRates {
		omitted = len(rates) - maxReceiverEventRates
		rates = rates[:maxReceiverEventRates]
	}
	outputRates := make([]StreamingEventRate, 0, len(rates))
	for _, rate := range rates {
		outputRates = append(outputRates, StreamingEventRate{BatchTimeMS: rate.BatchTime, EventsPerSecond: rate.EventsPerSecond})
	}

	return StreamingReceiver{
		StreamID:          receiver.StreamID,
		StreamName:        sanitizeText(receiver.StreamName, maxText),
		IsActive:          receiver.IsActive,
		ExecutorID:        sanitizeText(receiver.ExecutorID, maxText),
		ExecutorHost:      sanitizeText(receiver.ExecutorHost, maxText),
		LastErrorTime:     formatTimestamp(receiver.LastErrorTime),
		LastErrorMessage:  sanitizeText(receiver.LastErrorMessage, maxText),
		LastError:         sanitizeText(receiver.LastError, maxText),
		AvgEventRate:      receiver.AvgEventRate,
		EventRates:        outputRates,
		EventRatesOmitted: omitted,
	}
}

// NewStreamingTool creates a new StreamingTool.
func NewStreamingTool(ctx context.Context, configs Configs) (*StreamingTool, error) {
	base, err := newBaseTool(ctx, configs)
	if err != nil {
		return nil, err
	}
	streamingTool := &StreamingTool{baseTool: base}
	description := streamingDescription + "\n" + diagnosisGuidance
	invokable, err := utils.InferTool(toolNameStreaming, description, streamingTool.Invoke)
	if err != nil {
		return nil, errors.Wrap(err, "failed to create sparkhistory_streaming")
	}
	streamingTool.InvokableTool = invokable
	return streamingTool, nil
}
