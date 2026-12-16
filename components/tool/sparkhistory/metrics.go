package sparkhistory

import (
	"math"
	"sort"

	sparkhistoryclient "github.com/webcenter-fr/eino-ext/libs/sparkhistory"
)

// defaultQuantiles is the fixed SHS quantile set requested and returned.
var defaultQuantiles = []float64{0, 0.5, 0.9, 0.95, 0.99, 1}

// totalsFromStage maps a stage attempt's flat Spark metrics to explicit units.
func totalsFromStage(stage sparkhistoryclient.StageData) MetricTotals {
	return MetricTotals{
		ExecutorDeserializeTimeMS:    stage.ExecutorDeserializeTime,
		ExecutorDeserializeCPUTimeNS: stage.ExecutorDeserializeCPUTime,
		ExecutorRunTimeMS:            stage.ExecutorRunTime,
		ExecutorCPUTimeNS:            stage.ExecutorCPUTime,
		ResultSizeBytes:              stage.ResultSize,
		JVMGCTimeMS:                  stage.JVMGCTime,
		ResultSerializationTimeMS:    stage.ResultSerializationTime,
		MemoryBytesSpilled:           stage.MemoryBytesSpilled,
		DiskBytesSpilled:             stage.DiskBytesSpilled,
		PeakExecutionMemoryBytes:     stage.PeakExecutionMemory,
		InputBytes:                   stage.InputBytes,
		InputRecords:                 stage.InputRecords,
		OutputBytes:                  stage.OutputBytes,
		OutputRecords:                stage.OutputRecords,
		ShuffleReadBytes:             stage.ShuffleReadBytes,
		ShuffleReadRecords:           stage.ShuffleReadRecords,
		ShuffleRemoteBytesRead:       stage.ShuffleRemoteBytesRead,
		ShuffleRemoteBytesReadToDisk: stage.ShuffleRemoteBytesReadToDisk,
		ShuffleLocalBytesRead:        stage.ShuffleLocalBytesRead,
		ShuffleFetchWaitTimeMS:       stage.ShuffleFetchWaitTime,
		ShuffleWriteBytes:            stage.ShuffleWriteBytes,
		ShuffleWriteRecords:          stage.ShuffleWriteRecords,
		ShuffleWriteTimeNS:           stage.ShuffleWriteTime,
	}
}

// totalsFromTask maps native task metrics to explicit units. Task-level total
// shuffle read bytes are remote plus local reads.
func totalsFromTask(metrics sparkhistoryclient.TaskMetrics) MetricTotals {
	return MetricTotals{
		ExecutorDeserializeTimeMS:    metrics.ExecutorDeserializeTime,
		ExecutorDeserializeCPUTimeNS: metrics.ExecutorDeserializeCPUTime,
		ExecutorRunTimeMS:            metrics.ExecutorRunTime,
		ExecutorCPUTimeNS:            metrics.ExecutorCPUTime,
		ResultSizeBytes:              metrics.ResultSize,
		JVMGCTimeMS:                  metrics.JVMGCTime,
		ResultSerializationTimeMS:    metrics.ResultSerializationTime,
		MemoryBytesSpilled:           metrics.MemoryBytesSpilled,
		DiskBytesSpilled:             metrics.DiskBytesSpilled,
		PeakExecutionMemoryBytes:     metrics.PeakExecutionMemory,
		InputBytes:                   metrics.InputMetrics.BytesRead,
		InputRecords:                 metrics.InputMetrics.RecordsRead,
		OutputBytes:                  metrics.OutputMetrics.BytesWritten,
		OutputRecords:                metrics.OutputMetrics.RecordsWritten,
		ShuffleReadBytes:             metrics.ShuffleReadMetrics.RemoteBytesRead + metrics.ShuffleReadMetrics.LocalBytesRead,
		ShuffleReadRecords:           metrics.ShuffleReadMetrics.RecordsRead,
		ShuffleRemoteBytesRead:       metrics.ShuffleReadMetrics.RemoteBytesRead,
		ShuffleRemoteBytesReadToDisk: metrics.ShuffleReadMetrics.RemoteBytesReadToDisk,
		ShuffleLocalBytesRead:        metrics.ShuffleReadMetrics.LocalBytesRead,
		ShuffleFetchWaitTimeMS:       metrics.ShuffleReadMetrics.FetchWaitTime,
		ShuffleWriteBytes:            metrics.ShuffleWriteMetrics.BytesWritten,
		ShuffleWriteRecords:          metrics.ShuffleWriteMetrics.RecordsWritten,
		ShuffleWriteTimeNS:           metrics.ShuffleWriteMetrics.WriteTime,
	}
}

// quantilesFromDistribution aligns every metric array with the quantile array.
// Absent metrics stay nil; a present but shorter array keeps its aligned values
// and adds one warning naming the metric.
func quantilesFromDistribution(distribution sparkhistoryclient.TaskMetricDistributions, warnings *[]string) *MetricQuantiles {
	quantiles := distribution.Quantiles
	return &MetricQuantiles{
		DurationMS:                   alignedQuantiles(quantiles, distribution.Duration, "duration", warnings),
		ExecutorDeserializeTimeMS:    alignedQuantiles(quantiles, distribution.ExecutorDeserializeTime, "executorDeserializeTime", warnings),
		ExecutorDeserializeCPUTimeNS: alignedQuantiles(quantiles, distribution.ExecutorDeserializeCPUTime, "executorDeserializeCpuTime", warnings),
		ExecutorRunTimeMS:            alignedQuantiles(quantiles, distribution.ExecutorRunTime, "executorRunTime", warnings),
		ExecutorCPUTimeNS:            alignedQuantiles(quantiles, distribution.ExecutorCPUTime, "executorCpuTime", warnings),
		ResultSizeBytes:              alignedQuantiles(quantiles, distribution.ResultSize, "resultSize", warnings),
		JVMGCTimeMS:                  alignedQuantiles(quantiles, distribution.JVMGCTime, "jvmGcTime", warnings),
		ResultSerializationTimeMS:    alignedQuantiles(quantiles, distribution.ResultSerializationTime, "resultSerializationTime", warnings),
		MemoryBytesSpilled:           alignedQuantiles(quantiles, distribution.MemoryBytesSpilled, "memoryBytesSpilled", warnings),
		DiskBytesSpilled:             alignedQuantiles(quantiles, distribution.DiskBytesSpilled, "diskBytesSpilled", warnings),
		PeakExecutionMemoryBytes:     alignedQuantiles(quantiles, distribution.PeakExecutionMemory, "peakExecutionMemory", warnings),
		InputBytes:                   alignedQuantiles(quantiles, distribution.InputMetrics.BytesRead, "inputMetrics.bytesRead", warnings),
		InputRecords:                 alignedQuantiles(quantiles, distribution.InputMetrics.RecordsRead, "inputMetrics.recordsRead", warnings),
		OutputBytes:                  alignedQuantiles(quantiles, distribution.OutputMetrics.BytesWritten, "outputMetrics.bytesWritten", warnings),
		OutputRecords:                alignedQuantiles(quantiles, distribution.OutputMetrics.RecordsWritten, "outputMetrics.recordsWritten", warnings),
		ShuffleReadBytes:             alignedQuantiles(quantiles, distribution.ShuffleReadMetrics.ReadBytes, "shuffleReadMetrics.readBytes", warnings),
		ShuffleReadRecords:           alignedQuantiles(quantiles, distribution.ShuffleReadMetrics.ReadRecords, "shuffleReadMetrics.readRecords", warnings),
		ShuffleRemoteBytesRead:       alignedQuantiles(quantiles, distribution.ShuffleReadMetrics.RemoteBytesRead, "shuffleReadMetrics.remoteBytesRead", warnings),
		ShuffleRemoteBytesReadToDisk: alignedQuantiles(quantiles, distribution.ShuffleReadMetrics.RemoteBytesReadToDisk, "shuffleReadMetrics.remoteBytesReadToDisk", warnings),
		ShuffleLocalBytesRead:        alignedQuantiles(quantiles, distribution.ShuffleReadMetrics.LocalBytesRead, "shuffleReadMetrics.localBytesRead", warnings),
		ShuffleFetchWaitTimeMS:       alignedQuantiles(quantiles, distribution.ShuffleReadMetrics.FetchWaitTime, "shuffleReadMetrics.fetchWaitTime", warnings),
		ShuffleWriteBytes:            alignedQuantiles(quantiles, distribution.ShuffleWriteMetrics.WriteBytes, "shuffleWriteMetrics.writeBytes", warnings),
		ShuffleWriteRecords:          alignedQuantiles(quantiles, distribution.ShuffleWriteMetrics.WriteRecords, "shuffleWriteMetrics.writeRecords", warnings),
		ShuffleWriteTimeNS:           alignedQuantiles(quantiles, distribution.ShuffleWriteMetrics.WriteTime, "shuffleWriteMetrics.writeTime", warnings),
		SchedulerDelayMS:             alignedQuantiles(quantiles, distribution.SchedulerDelay, "schedulerDelay", warnings),
		GettingResultTimeMS:          alignedQuantiles(quantiles, distribution.GettingResultTime, "gettingResultTime", warnings),
	}
}

// alignedQuantiles zips quantiles with values by index. It never indexes past
// the values array.
func alignedQuantiles(quantiles, values []float64, metric string, warnings *[]string) *QuantileValues {
	if len(values) == 0 {
		return nil
	}
	if len(quantiles) == 0 {
		if warnings != nil {
			*warnings = append(*warnings, "quantiles are missing; metric "+metric+" cannot be aligned")
		}
		return nil
	}
	if len(values) < len(quantiles) && warnings != nil {
		*warnings = append(*warnings, "metric "+metric+" has fewer quantile values than quantiles; missing entries are omitted")
	}

	result := &QuantileValues{}
	for i, quantile := range quantiles {
		if i >= len(values) {
			break
		}
		value := values[i]
		switch {
		case nearlyEqual(quantile, 0):
			result.Min = &value
		case nearlyEqual(quantile, 0.5):
			result.P50 = &value
		case nearlyEqual(quantile, 0.9):
			result.P90 = &value
		case nearlyEqual(quantile, 0.95):
			result.P95 = &value
		case nearlyEqual(quantile, 0.99):
			result.P99 = &value
		case nearlyEqual(quantile, 1):
			result.Max = &value
		}
	}
	if result.Min == nil && result.P50 == nil && result.P90 == nil &&
		result.P95 == nil && result.P99 == nil && result.Max == nil {
		return nil
	}
	return result
}

func nearlyEqual(left, right float64) bool {
	return math.Abs(left-right) < 1e-9
}

func quantileMax(values *QuantileValues) *float64 {
	if values == nil {
		return nil
	}
	return values.Max
}

func quantileP50(values *QuantileValues) *float64 {
	if values == nil {
		return nil
	}
	return values.P50
}

func quantileP95(values *QuantileValues) *float64 {
	if values == nil {
		return nil
	}
	return values.P95
}

// positiveRatio returns numerator/denominator only when both are available and
// the denominator is strictly positive; never NaN or Inf.
func positiveRatio(numerator, denominator *float64) *float64 {
	if numerator == nil || denominator == nil || *denominator <= 0 {
		return nil
	}
	ratio := *numerator / *denominator
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return nil
	}
	return &ratio
}

// groupFailureReasons groups sampled failed tasks by their full sanitized
// reason, count descending then reason ascending, capped at maxGroups.
func groupFailureReasons(tasks []TaskOutput, maxGroups int) (groups []FailureReasonGroup, omitted int) {
	const noMessage = "(no error message)"
	counts := make(map[string]int, len(tasks))
	for _, task := range tasks {
		reason := task.ErrorMessage
		if reason == "" {
			reason = noMessage
		}
		counts[reason]++
	}

	all := make([]FailureReasonGroup, 0, len(counts))
	for reason, count := range counts {
		all = append(all, FailureReasonGroup{Reason: reason, Count: count})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Count != all[j].Count {
			return all[i].Count > all[j].Count
		}
		return all[i].Reason < all[j].Reason
	})

	if maxGroups > 0 && len(all) > maxGroups {
		omitted = len(all) - maxGroups
		all = all[:maxGroups]
	}
	return all, omitted
}
