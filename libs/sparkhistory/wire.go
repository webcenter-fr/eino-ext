package sparkhistory

import (
	"emperror.dev/errors"
	"github.com/goccy/go-json"
)

// VersionInfo is the response of GET /version.
type VersionInfo struct {
	Spark string `json:"spark"`
}

// ApplicationInfo is a SHS application summary. Names are not unique; ID is.
type ApplicationInfo struct {
	ID                  string                   `json:"id"`
	Name                string                   `json:"name"`
	CoresGranted        *int                     `json:"coresGranted"`
	MaxCores            *int                     `json:"maxCores"`
	CoresPerExecutor    *int                     `json:"coresPerExecutor"`
	MemoryPerExecutorMB *int                     `json:"memoryPerExecutorMB"`
	Attempts            []ApplicationAttemptInfo `json:"attempts"`
}

// ApplicationAttemptInfo describes one application attempt.
type ApplicationAttemptInfo struct {
	AttemptID    string         `json:"attemptId"`
	StartTime    SparkTimestamp `json:"startTime"`
	EndTime      SparkTimestamp `json:"endTime"`
	LastUpdated  SparkTimestamp `json:"lastUpdated"`
	Duration     int64          `json:"duration"`
	SparkUser    string         `json:"sparkUser"`
	Completed    bool           `json:"completed"`
	SparkVersion string         `json:"appSparkVersion"`
}

// JobData is a SHS job, with counters and the killed-task summary.
type JobData struct {
	JobID               int64           `json:"jobId"`
	Name                string          `json:"name"`
	Description         string          `json:"description"`
	SubmissionTime      *SparkTimestamp `json:"submissionTime"`
	CompletionTime      *SparkTimestamp `json:"completionTime"`
	StageIDs            []int64         `json:"stageIds"`
	JobGroup            string          `json:"jobGroup"`
	JobTags             []string        `json:"jobTags"`
	Status              string          `json:"status"`
	NumTasks            int             `json:"numTasks"`
	NumActiveTasks      int             `json:"numActiveTasks"`
	NumCompletedTasks   int             `json:"numCompletedTasks"`
	NumSkippedTasks     int             `json:"numSkippedTasks"`
	NumFailedTasks      int             `json:"numFailedTasks"`
	NumKilledTasks      int             `json:"numKilledTasks"`
	NumCompletedIndices int             `json:"numCompletedIndices"`
	NumActiveStages     int             `json:"numActiveStages"`
	NumCompletedStages  int             `json:"numCompletedStages"`
	NumSkippedStages    int             `json:"numSkippedStages"`
	NumFailedStages     int             `json:"numFailedStages"`
	KilledTasksSummary  map[string]int  `json:"killedTasksSummary"`
}

// StageData is a SHS stage attempt with flat metrics and optional summaries.
type StageData struct {
	Status                       string                   `json:"status"`
	StageID                      int64                    `json:"stageId"`
	AttemptID                    int64                    `json:"attemptId"`
	NumTasks                     int                      `json:"numTasks"`
	NumActiveTasks               int                      `json:"numActiveTasks"`
	NumCompleteTasks             int                      `json:"numCompleteTasks"`
	NumFailedTasks               int                      `json:"numFailedTasks"`
	NumKilledTasks               int                      `json:"numKilledTasks"`
	NumCompletedIndices          int                      `json:"numCompletedIndices"`
	SubmissionTime               *SparkTimestamp          `json:"submissionTime"`
	FirstTaskLaunchedTime        *SparkTimestamp          `json:"firstTaskLaunchedTime"`
	CompletionTime               *SparkTimestamp          `json:"completionTime"`
	FailureReason                string                   `json:"failureReason"`
	ExecutorDeserializeTime      int64                    `json:"executorDeserializeTime"`
	ExecutorDeserializeCPUTime   int64                    `json:"executorDeserializeCpuTime"`
	ExecutorRunTime              int64                    `json:"executorRunTime"`
	ExecutorCPUTime              int64                    `json:"executorCpuTime"`
	ResultSize                   int64                    `json:"resultSize"`
	JVMGCTime                    int64                    `json:"jvmGcTime"`
	ResultSerializationTime      int64                    `json:"resultSerializationTime"`
	MemoryBytesSpilled           int64                    `json:"memoryBytesSpilled"`
	DiskBytesSpilled             int64                    `json:"diskBytesSpilled"`
	PeakExecutionMemory          int64                    `json:"peakExecutionMemory"`
	InputBytes                   int64                    `json:"inputBytes"`
	InputRecords                 int64                    `json:"inputRecords"`
	OutputBytes                  int64                    `json:"outputBytes"`
	OutputRecords                int64                    `json:"outputRecords"`
	ShuffleReadBytes             int64                    `json:"shuffleReadBytes"`
	ShuffleReadRecords           int64                    `json:"shuffleReadRecords"`
	ShuffleRemoteBytesRead       int64                    `json:"shuffleRemoteBytesRead"`
	ShuffleRemoteBytesReadToDisk int64                    `json:"shuffleRemoteBytesReadToDisk"`
	ShuffleLocalBytesRead        int64                    `json:"shuffleLocalBytesRead"`
	ShuffleFetchWaitTime         int64                    `json:"shuffleFetchWaitTime"`
	ShuffleWriteBytes            int64                    `json:"shuffleWriteBytes"`
	ShuffleWriteTime             int64                    `json:"shuffleWriteTime"`
	ShuffleWriteRecords          int64                    `json:"shuffleWriteRecords"`
	Name                         string                   `json:"name"`
	Description                  string                   `json:"description"`
	Details                      string                   `json:"details"`
	SchedulingPool               string                   `json:"schedulingPool"`
	RDDIDs                       []int64                  `json:"rddIds"`
	ResourceProfileID            int                      `json:"resourceProfileId"`
	SpeculationSummary           *SpeculationStageSummary `json:"speculationSummary"`
	TaskMetricsDistributions     *TaskMetricDistributions `json:"taskMetricsDistributions"`
}

// SpeculationStageSummary counts speculative tasks for a stage attempt.
type SpeculationStageSummary struct {
	NumTasks          int `json:"numTasks"`
	NumActiveTasks    int `json:"numActiveTasks"`
	NumCompletedTasks int `json:"numCompletedTasks"`
	NumFailedTasks    int `json:"numFailedTasks"`
	NumKilledTasks    int `json:"numKilledTasks"`
}

// TaskMetricDistributions is the SHS-computed quantile distribution for a
// stage attempt. Arrays are aligned with Quantiles by index.
type TaskMetricDistributions struct {
	Quantiles                  []float64                       `json:"quantiles"`
	Duration                   []float64                       `json:"duration"`
	ExecutorDeserializeTime    []float64                       `json:"executorDeserializeTime"`
	ExecutorDeserializeCPUTime []float64                       `json:"executorDeserializeCpuTime"`
	ExecutorRunTime            []float64                       `json:"executorRunTime"`
	ExecutorCPUTime            []float64                       `json:"executorCpuTime"`
	ResultSize                 []float64                       `json:"resultSize"`
	JVMGCTime                  []float64                       `json:"jvmGcTime"`
	ResultSerializationTime    []float64                       `json:"resultSerializationTime"`
	GettingResultTime          []float64                       `json:"gettingResultTime"`
	SchedulerDelay             []float64                       `json:"schedulerDelay"`
	PeakExecutionMemory        []float64                       `json:"peakExecutionMemory"`
	MemoryBytesSpilled         []float64                       `json:"memoryBytesSpilled"`
	DiskBytesSpilled           []float64                       `json:"diskBytesSpilled"`
	InputMetrics               InputMetricDistributions        `json:"inputMetrics"`
	OutputMetrics              OutputMetricDistributions       `json:"outputMetrics"`
	ShuffleReadMetrics         ShuffleReadMetricDistributions  `json:"shuffleReadMetrics"`
	ShuffleWriteMetrics        ShuffleWriteMetricDistributions `json:"shuffleWriteMetrics"`
}

// InputMetricDistributions holds input quantiles.
type InputMetricDistributions struct {
	BytesRead   []float64 `json:"bytesRead"`
	RecordsRead []float64 `json:"recordsRead"`
}

// OutputMetricDistributions holds output quantiles.
type OutputMetricDistributions struct {
	BytesWritten   []float64 `json:"bytesWritten"`
	RecordsWritten []float64 `json:"recordsWritten"`
}

// ShuffleReadMetricDistributions holds shuffle-read quantiles.
type ShuffleReadMetricDistributions struct {
	ReadBytes             []float64 `json:"readBytes"`
	ReadRecords           []float64 `json:"readRecords"`
	RemoteBlocksFetched   []float64 `json:"remoteBlocksFetched"`
	LocalBlocksFetched    []float64 `json:"localBlocksFetched"`
	FetchWaitTime         []float64 `json:"fetchWaitTime"`
	RemoteBytesRead       []float64 `json:"remoteBytesRead"`
	RemoteBytesReadToDisk []float64 `json:"remoteBytesReadToDisk"`
	LocalBytesRead        []float64 `json:"localBytesRead"`
	TotalBlocksFetched    []float64 `json:"totalBlocksFetched"`
}

// ShuffleWriteMetricDistributions holds shuffle-write quantiles.
type ShuffleWriteMetricDistributions struct {
	WriteBytes   []float64 `json:"writeBytes"`
	WriteRecords []float64 `json:"writeRecords"`
	WriteTime    []float64 `json:"writeTime"`
}

// TaskData is a SHS task. Metrics use Spark's native units: executor and GC
// times are milliseconds, CPU times nanoseconds, byte and record counts integers.
type TaskData struct {
	TaskID            int64          `json:"taskId"`
	Index             int            `json:"index"`
	Attempt           int            `json:"attempt"`
	PartitionID       int            `json:"partitionId"`
	LaunchTime        SparkTimestamp `json:"launchTime"`
	Duration          *int64         `json:"duration"`
	ExecutorID        string         `json:"executorId"`
	Host              string         `json:"host"`
	Status            string         `json:"status"`
	TaskLocality      string         `json:"taskLocality"`
	Speculative       bool           `json:"speculative"`
	ErrorMessage      string         `json:"errorMessage"`
	TaskMetrics       *TaskMetrics   `json:"taskMetrics"`
	SchedulerDelay    int64          `json:"schedulerDelay"`
	GettingResultTime int64          `json:"gettingResultTime"`
}

// TaskMetrics holds Spark's native task metrics.
type TaskMetrics struct {
	ExecutorDeserializeTime    int64               `json:"executorDeserializeTime"`
	ExecutorDeserializeCPUTime int64               `json:"executorDeserializeCpuTime"`
	ExecutorRunTime            int64               `json:"executorRunTime"`
	ExecutorCPUTime            int64               `json:"executorCpuTime"`
	ResultSize                 int64               `json:"resultSize"`
	JVMGCTime                  int64               `json:"jvmGcTime"`
	ResultSerializationTime    int64               `json:"resultSerializationTime"`
	MemoryBytesSpilled         int64               `json:"memoryBytesSpilled"`
	DiskBytesSpilled           int64               `json:"diskBytesSpilled"`
	PeakExecutionMemory        int64               `json:"peakExecutionMemory"`
	InputMetrics               InputMetrics        `json:"inputMetrics"`
	OutputMetrics              OutputMetrics       `json:"outputMetrics"`
	ShuffleReadMetrics         ShuffleReadMetrics  `json:"shuffleReadMetrics"`
	ShuffleWriteMetrics        ShuffleWriteMetrics `json:"shuffleWriteMetrics"`
}

// InputMetrics holds native input counters.
type InputMetrics struct {
	BytesRead   int64 `json:"bytesRead"`
	RecordsRead int64 `json:"recordsRead"`
}

// OutputMetrics holds native output counters.
type OutputMetrics struct {
	BytesWritten   int64 `json:"bytesWritten"`
	RecordsWritten int64 `json:"recordsWritten"`
}

// ShuffleReadMetrics holds native shuffle-read counters. FetchWaitTime is in
// milliseconds; the other values are counts or bytes.
type ShuffleReadMetrics struct {
	RemoteBlocksFetched   int64 `json:"remoteBlocksFetched"`
	LocalBlocksFetched    int64 `json:"localBlocksFetched"`
	FetchWaitTime         int64 `json:"fetchWaitTime"`
	RemoteBytesRead       int64 `json:"remoteBytesRead"`
	RemoteBytesReadToDisk int64 `json:"remoteBytesReadToDisk"`
	LocalBytesRead        int64 `json:"localBytesRead"`
	RecordsRead           int64 `json:"recordsRead"`
}

// ShuffleWriteMetrics holds native shuffle-write counters. WriteTime is in
// nanoseconds.
type ShuffleWriteMetrics struct {
	BytesWritten   int64 `json:"bytesWritten"`
	WriteTime      int64 `json:"writeTime"`
	RecordsWritten int64 `json:"recordsWritten"`
}

// ExecutorSummary is a SHS executor. Executor log URLs and arbitrary resource
// maps are intentionally not decoded.
type ExecutorSummary struct {
	ID                string           `json:"id"`
	HostPort          string           `json:"hostPort"`
	IsActive          bool             `json:"isActive"`
	RDDBlocks         int              `json:"rddBlocks"`
	MemoryUsed        int64            `json:"memoryUsed"`
	DiskUsed          int64            `json:"diskUsed"`
	TotalCores        int              `json:"totalCores"`
	MaxTasks          int              `json:"maxTasks"`
	ActiveTasks       int              `json:"activeTasks"`
	FailedTasks       int              `json:"failedTasks"`
	CompletedTasks    int              `json:"completedTasks"`
	TotalTasks        int              `json:"totalTasks"`
	TotalDuration     int64            `json:"totalDuration"`
	TotalGCTime       int64            `json:"totalGCTime"`
	TotalInputBytes   int64            `json:"totalInputBytes"`
	TotalShuffleRead  int64            `json:"totalShuffleRead"`
	TotalShuffleWrite int64            `json:"totalShuffleWrite"`
	MaxMemory         int64            `json:"maxMemory"`
	AddTime           SparkTimestamp   `json:"addTime"`
	RemoveTime        *SparkTimestamp  `json:"removeTime"`
	RemoveReason      string           `json:"removeReason"`
	MemoryMetrics     *MemoryMetrics   `json:"memoryMetrics"`
	PeakMemoryMetrics map[string]int64 `json:"peakMemoryMetrics"`
	ResourceProfileID int              `json:"resourceProfileId"`
	IsExcluded        bool             `json:"isExcluded"`
	ExcludedInStages  []int64          `json:"excludedInStages"`
}

// MemoryMetrics holds executor storage-memory values in bytes.
type MemoryMetrics struct {
	UsedOnHeapStorageMemory   int64 `json:"usedOnHeapStorageMemory"`
	UsedOffHeapStorageMemory  int64 `json:"usedOffHeapStorageMemory"`
	TotalOnHeapStorageMemory  int64 `json:"totalOnHeapStorageMemory"`
	TotalOffHeapStorageMemory int64 `json:"totalOffHeapStorageMemory"`
}

// ApplicationEnvironmentInfo is the redacted environment endpoint response.
type ApplicationEnvironmentInfo struct {
	Runtime           RuntimeInfo           `json:"runtime"`
	SparkProperties   []PropertyPair        `json:"sparkProperties"`
	HadoopProperties  []PropertyPair        `json:"hadoopProperties"`
	SystemProperties  []PropertyPair        `json:"systemProperties"`
	MetricsProperties []PropertyPair        `json:"metricsProperties"`
	ClasspathEntries  []PropertyPair        `json:"classpathEntries"`
	ResourceProfiles  []ResourceProfileInfo `json:"resourceProfiles"`
}

// RuntimeInfo holds the application runtime versions and Java home.
type RuntimeInfo struct {
	JavaVersion  string `json:"javaVersion"`
	JavaHome     string `json:"javaHome"`
	ScalaVersion string `json:"scalaVersion"`
}

// PropertyPair is a Spark [name, value] two-element array.
type PropertyPair struct {
	Name  string
	Value string
}

// UnmarshalJSON accepts exactly a two-element JSON string array.
func (p *PropertyPair) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return errors.Wrap(err, "invalid property pair")
	}
	if len(raw) != 2 {
		return errors.Errorf("invalid property pair: expected 2 elements, got %d", len(raw))
	}
	if err := json.Unmarshal(raw[0], &p.Name); err != nil {
		return errors.Wrap(err, "invalid property name at index 0")
	}
	if err := json.Unmarshal(raw[1], &p.Value); err != nil {
		return errors.Wrap(err, "invalid property value at index 1")
	}
	return nil
}

// ResourceProfileInfo holds one resource profile and its raw resource maps.
type ResourceProfileInfo struct {
	ID                int            `json:"id"`
	ExecutorResources map[string]any `json:"executorResources"`
	TaskResources     map[string]any `json:"taskResources"`
}

// SQLExecutionData is a SQL execution, with plan graph when requested.
type SQLExecutionData struct {
	ID              int64              `json:"id"`
	Status          string             `json:"status"`
	Description     string             `json:"description"`
	PlanDescription string             `json:"planDescription"`
	SubmissionTime  SparkTimestamp     `json:"submissionTime"`
	Duration        int64              `json:"duration"`
	RunningJobIDs   []int64            `json:"runningJobIds"`
	SuccessJobIDs   []int64            `json:"successJobIds"`
	FailedJobIDs    []int64            `json:"failedJobIds"`
	Nodes           []SQLNode          `json:"nodes"`
	Edges           []SQLPlanGraphEdge `json:"edges"`
}

// SQLNode is a physical-plan graph node.
type SQLNode struct {
	NodeID              int64       `json:"nodeId"`
	NodeName            string      `json:"nodeName"`
	WholeStageCodegenID *int64      `json:"wholeStageCodegenId"`
	Metrics             []SQLMetric `json:"metrics"`
}

// SQLMetric is a preformatted Spark metric name/value pair.
type SQLMetric struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// SQLPlanGraphEdge is a physical-plan graph edge.
type SQLPlanGraphEdge struct {
	FromID int64 `json:"fromId"`
	ToID   int64 `json:"toId"`
}

// StreamingStatistics is the DStreams statistics response.
type StreamingStatistics struct {
	StartTime                   SparkTimestamp `json:"startTime"`
	BatchDuration               int64          `json:"batchDuration"`
	NumReceivers                int            `json:"numReceivers"`
	NumActiveReceivers          int            `json:"numActiveReceivers"`
	NumInactiveReceivers        int            `json:"numInactiveReceivers"`
	NumTotalCompletedBatches    int64          `json:"numTotalCompletedBatches"`
	NumRetainedCompletedBatches int64          `json:"numRetainedCompletedBatches"`
	NumActiveBatches            int64          `json:"numActiveBatches"`
	NumProcessedRecords         int64          `json:"numProcessedRecords"`
	NumReceivedRecords          int64          `json:"numReceivedRecords"`
	AvgInputRate                *float64       `json:"avgInputRate"`
	AvgSchedulingDelay          *int64         `json:"avgSchedulingDelay"`
	AvgProcessingTime           *int64         `json:"avgProcessingTime"`
	AvgTotalDelay               *int64         `json:"avgTotalDelay"`
}

// StreamingBatchInfo is a DStreams batch.
type StreamingBatchInfo struct {
	BatchID               int64          `json:"batchId"`
	BatchTime             SparkTimestamp `json:"batchTime"`
	Status                string         `json:"status"`
	BatchDuration         int64          `json:"batchDuration"`
	InputSize             int64          `json:"inputSize"`
	SchedulingDelay       *int64         `json:"schedulingDelay"`
	ProcessingTime        *int64         `json:"processingTime"`
	TotalDelay            *int64         `json:"totalDelay"`
	NumActiveOutputOps    int            `json:"numActiveOutputOps"`
	NumCompletedOutputOps int            `json:"numCompletedOutputOps"`
	NumFailedOutputOps    int            `json:"numFailedOutputOps"`
	NumTotalOutputOps     int            `json:"numTotalOutputOps"`
	FirstFailureReason    string         `json:"firstFailureReason"`
}

// StreamingReceiverInfo is a DStreams receiver.
type StreamingReceiverInfo struct {
	StreamID         int                  `json:"streamId"`
	StreamName       string               `json:"streamName"`
	IsActive         *bool                `json:"isActive"`
	ExecutorID       string               `json:"executorId"`
	ExecutorHost     string               `json:"executorHost"`
	LastErrorTime    *SparkTimestamp      `json:"lastErrorTime"`
	LastErrorMessage string               `json:"lastErrorMessage"`
	LastError        string               `json:"lastError"`
	AvgEventRate     *float64             `json:"avgEventRate"`
	EventRates       []StreamingEventRate `json:"eventRates"`
}

// StreamingEventRate is a DStreams [batchTime, eventsPerSecond] pair.
type StreamingEventRate struct {
	BatchTime       int64
	EventsPerSecond float64
}

// UnmarshalJSON accepts exactly a two-element JSON [batchTime, rate] array.
func (r *StreamingEventRate) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return errors.Wrap(err, "invalid event rate pair")
	}
	if len(raw) != 2 {
		return errors.Errorf("invalid event rate pair: expected 2 elements, got %d", len(raw))
	}
	if err := json.Unmarshal(raw[0], &r.BatchTime); err != nil {
		return errors.Wrap(err, "invalid batch time at index 0")
	}
	if err := json.Unmarshal(raw[1], &r.EventsPerSecond); err != nil {
		return errors.Wrap(err, "invalid event rate at index 1")
	}
	return nil
}
