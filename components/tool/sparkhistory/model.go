package sparkhistory

// ListMeta reports local filtering and truncation for list tools.
type ListMeta struct {
	Scanned        int    `json:"scanned"`
	Matched        int    `json:"matched"`
	Returned       int    `json:"returned"`
	ResultsOmitted int    `json:"resultsOmitted"`
	Note           string `json:"note,omitempty"`
}

// ApplicationListOutput is the normalized application discovery result.
type ApplicationListOutput struct {
	Applications     []ApplicationSummary `json:"applications"`
	Meta             ListMeta             `json:"meta"`
	ScanLimitReached bool                 `json:"scanLimitReached"`
}

// ApplicationSummary is a normalized SHS application.
type ApplicationSummary struct {
	ApplicationID       string                    `json:"applicationID"`
	Name                string                    `json:"name"`
	Status              string                    `json:"status"`
	AttemptCount        int                       `json:"attemptCount"`
	LatestAttempt       *ApplicationAttemptOutput `json:"latestAttempt,omitempty"`
	CoresGranted        *int                      `json:"coresGranted,omitempty"`
	MaxCores            *int                      `json:"maxCores,omitempty"`
	CoresPerExecutor    *int                      `json:"coresPerExecutor,omitempty"`
	MemoryPerExecutorMB *int                      `json:"memoryPerExecutorMB,omitempty"`
}

// ApplicationAttemptOutput is a normalized application attempt.
type ApplicationAttemptOutput struct {
	AttemptID    string `json:"attemptID,omitempty"`
	StartTime    string `json:"startTime"`
	EndTime      string `json:"endTime,omitempty"`
	LastUpdated  string `json:"lastUpdated,omitempty"`
	DurationMS   int64  `json:"durationMS"`
	SparkUser    string `json:"sparkUser"`
	Completed    bool   `json:"completed"`
	SparkVersion string `json:"sparkVersion"`
}

// ApplicationDescribeOutput is the application overview with resources.
type ApplicationDescribeOutput struct {
	Application     ApplicationSummary         `json:"application"`
	Attempts        []ApplicationAttemptOutput `json:"attempts"`
	SelectedAttempt *ApplicationAttemptOutput  `json:"selectedAttempt,omitempty"`
	ResourceSummary ResourceSummary            `json:"resourceSummary"`
}

// ResourceSummary aggregates executor resources and task metrics. The driver is
// reported separately and excluded from every non-driver aggregate.
type ResourceSummary struct {
	Driver                       *ExecutorOutput `json:"driver,omitempty"`
	ActiveExecutors              int             `json:"activeExecutors"`
	InactiveExecutors            int             `json:"inactiveExecutors"`
	ActiveExecutorCores          int             `json:"activeExecutorCores"`
	ActiveExecutorMaxMemoryBytes int64           `json:"activeExecutorMaxMemoryBytes"`
	ActiveTasks                  int             `json:"activeTasks"`
	CompletedTasks               int             `json:"completedTasks"`
	FailedTasks                  int             `json:"failedTasks"`
	TotalTasks                   int             `json:"totalTasks"`
	TotalDurationMS              int64           `json:"totalDurationMS"`
	TotalGCTimeMS                int64           `json:"totalGCTimeMS"`
	TotalInputBytes              int64           `json:"totalInputBytes"`
	TotalShuffleReadBytes        int64           `json:"totalShuffleReadBytes"`
	TotalShuffleWriteBytes       int64           `json:"totalShuffleWriteBytes"`
}

// JobToolOutput is the job list or job detail envelope.
type JobToolOutput struct {
	Job  *JobOutput  `json:"job,omitempty"`
	Jobs []JobOutput `json:"jobs,omitempty"`
	Meta *ListMeta   `json:"meta,omitempty"`
}

// JobOutput is a normalized job.
type JobOutput struct {
	JobID               int64        `json:"jobID"`
	Name                string       `json:"name"`
	Description         string       `json:"description,omitempty"`
	SubmissionTime      string       `json:"submissionTime,omitempty"`
	CompletionTime      string       `json:"completionTime,omitempty"`
	DurationMS          *int64       `json:"durationMS,omitempty"`
	StageIDs            []int64      `json:"stageIDs"`
	JobGroup            string       `json:"jobGroup,omitempty"`
	JobTags             []string     `json:"jobTags,omitempty"`
	Status              string       `json:"status"`
	NumTasks            int          `json:"numTasks"`
	NumActiveTasks      int          `json:"numActiveTasks"`
	NumCompletedTasks   int          `json:"numCompletedTasks"`
	NumSkippedTasks     int          `json:"numSkippedTasks"`
	NumFailedTasks      int          `json:"numFailedTasks"`
	NumKilledTasks      int          `json:"numKilledTasks"`
	NumCompletedIndices int          `json:"numCompletedIndices"`
	NumActiveStages     int          `json:"numActiveStages"`
	NumCompletedStages  int          `json:"numCompletedStages"`
	NumSkippedStages    int          `json:"numSkippedStages"`
	NumFailedStages     int          `json:"numFailedStages"`
	KilledTasksSummary  []CountValue `json:"killedTasksSummary,omitempty"`
}

// CountValue is a named counter.
type CountValue struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// StageListOutput is a normalized stage page.
type StageListOutput struct {
	Stages []StageSummary `json:"stages"`
	Meta   ListMeta       `json:"meta"`
}

// StageSummary is a normalized stage attempt with flat totals.
type StageSummary struct {
	StageID               int64        `json:"stageID"`
	StageAttemptID        int64        `json:"stageAttemptID"`
	Status                string       `json:"status"`
	Name                  string       `json:"name"`
	Description           string       `json:"description,omitempty"`
	SubmissionTime        string       `json:"submissionTime,omitempty"`
	FirstTaskLaunchedTime string       `json:"firstTaskLaunchedTime,omitempty"`
	CompletionTime        string       `json:"completionTime,omitempty"`
	DurationMS            *int64       `json:"durationMS,omitempty"`
	NumTasks              int          `json:"numTasks"`
	NumActiveTasks        int          `json:"numActiveTasks"`
	NumCompleteTasks      int          `json:"numCompleteTasks"`
	NumFailedTasks        int          `json:"numFailedTasks"`
	NumKilledTasks        int          `json:"numKilledTasks"`
	NumCompletedIndices   int          `json:"numCompletedIndices"`
	FailureReason         string       `json:"failureReason,omitempty"`
	SchedulingPool        string       `json:"schedulingPool,omitempty"`
	ResourceProfileID     int          `json:"resourceProfileID"`
	RDDIDs                []int64      `json:"rddIDs,omitempty"`
	Metrics               MetricTotals `json:"metrics"`
}

// StageDiagnoseOutput is the bounded stage diagnosis.
type StageDiagnoseOutput struct {
	Stage                      StageSummary         `json:"stage"`
	Quantiles                  []float64            `json:"quantiles"`
	TaskSummary                *MetricQuantiles     `json:"taskSummary,omitempty"`
	TaskSummarySource          string               `json:"taskSummarySource"`
	Skew                       SkewSignals          `json:"skew"`
	Speculation                *SpeculationSummary  `json:"speculation,omitempty"`
	SlowestSuccessfulTasks     []TaskOutput         `json:"slowestSuccessfulTasks"`
	FailedTasks                []TaskOutput         `json:"failedTasks"`
	FailureReasons             []FailureReasonGroup `json:"failureReasons"`
	FailureReasonGroupsOmitted int                  `json:"failureReasonGroupsOmitted"`
	FailedTaskSampleComplete   bool                 `json:"failedTaskSampleComplete"`
	Warnings                   []string             `json:"warnings,omitempty"`
}

// SpeculationSummary counts speculative tasks for a stage attempt.
type SpeculationSummary struct {
	NumTasks          int `json:"numTasks"`
	NumActiveTasks    int `json:"numActiveTasks"`
	NumCompletedTasks int `json:"numCompletedTasks"`
	NumFailedTasks    int `json:"numFailedTasks"`
	NumKilledTasks    int `json:"numKilledTasks"`
}

// FailureReasonGroup counts sampled failed tasks by sanitized reason.
type FailureReasonGroup struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// SkewSignals holds max/median and GC ratios. Ratios are nil when the
// denominator is missing or zero.
type SkewSignals struct {
	DurationMaxToMedian          *float64 `json:"durationMaxToMedian,omitempty"`
	DurationP95ToMedian          *float64 `json:"durationP95ToMedian,omitempty"`
	InputBytesMaxToMedian        *float64 `json:"inputBytesMaxToMedian,omitempty"`
	ShuffleReadBytesMaxToMedian  *float64 `json:"shuffleReadBytesMaxToMedian,omitempty"`
	ShuffleWriteBytesMaxToMedian *float64 `json:"shuffleWriteBytesMaxToMedian,omitempty"`
	MemorySpillMaxToMedian       *float64 `json:"memorySpillMaxToMedian,omitempty"`
	DiskSpillMaxToMedian         *float64 `json:"diskSpillMaxToMedian,omitempty"`
	GCTimeMaxToMedian            *float64 `json:"gcTimeMaxToMedian,omitempty"`
	GCTimeToExecutorRunTime      *float64 `json:"gcTimeToExecutorRunTime,omitempty"`
	MemoryBytesSpilledTotal      int64    `json:"memoryBytesSpilledTotal"`
	DiskBytesSpilledTotal        int64    `json:"diskBytesSpilledTotal"`
}

// MetricTotals holds Spark metric totals with explicit units.
type MetricTotals struct {
	ExecutorDeserializeTimeMS    int64 `json:"executorDeserializeTimeMS"`
	ExecutorDeserializeCPUTimeNS int64 `json:"executorDeserializeCPUTimeNS"`
	ExecutorRunTimeMS            int64 `json:"executorRunTimeMS"`
	ExecutorCPUTimeNS            int64 `json:"executorCPUTimeNS"`
	ResultSizeBytes              int64 `json:"resultSizeBytes"`
	JVMGCTimeMS                  int64 `json:"jvmGCTimeMS"`
	ResultSerializationTimeMS    int64 `json:"resultSerializationTimeMS"`
	MemoryBytesSpilled           int64 `json:"memoryBytesSpilled"`
	DiskBytesSpilled             int64 `json:"diskBytesSpilled"`
	PeakExecutionMemoryBytes     int64 `json:"peakExecutionMemoryBytes"`
	InputBytes                   int64 `json:"inputBytes"`
	InputRecords                 int64 `json:"inputRecords"`
	OutputBytes                  int64 `json:"outputBytes"`
	OutputRecords                int64 `json:"outputRecords"`
	ShuffleReadBytes             int64 `json:"shuffleReadBytes"`
	ShuffleReadRecords           int64 `json:"shuffleReadRecords"`
	ShuffleRemoteBytesRead       int64 `json:"shuffleRemoteBytesRead"`
	ShuffleRemoteBytesReadToDisk int64 `json:"shuffleRemoteBytesReadToDisk"`
	ShuffleLocalBytesRead        int64 `json:"shuffleLocalBytesRead"`
	ShuffleFetchWaitTimeMS       int64 `json:"shuffleFetchWaitTimeMS"`
	ShuffleWriteBytes            int64 `json:"shuffleWriteBytes"`
	ShuffleWriteRecords          int64 `json:"shuffleWriteRecords"`
	ShuffleWriteTimeNS           int64 `json:"shuffleWriteTimeNS"`
}

// MetricQuantiles holds aligned quantile values per metric.
type MetricQuantiles struct {
	DurationMS                   *QuantileValues `json:"durationMS,omitempty"`
	ExecutorDeserializeTimeMS    *QuantileValues `json:"executorDeserializeTimeMS,omitempty"`
	ExecutorDeserializeCPUTimeNS *QuantileValues `json:"executorDeserializeCPUTimeNS,omitempty"`
	ExecutorRunTimeMS            *QuantileValues `json:"executorRunTimeMS,omitempty"`
	ExecutorCPUTimeNS            *QuantileValues `json:"executorCPUTimeNS,omitempty"`
	ResultSizeBytes              *QuantileValues `json:"resultSizeBytes,omitempty"`
	JVMGCTimeMS                  *QuantileValues `json:"jvmGCTimeMS,omitempty"`
	ResultSerializationTimeMS    *QuantileValues `json:"resultSerializationTimeMS,omitempty"`
	MemoryBytesSpilled           *QuantileValues `json:"memoryBytesSpilled,omitempty"`
	DiskBytesSpilled             *QuantileValues `json:"diskBytesSpilled,omitempty"`
	PeakExecutionMemoryBytes     *QuantileValues `json:"peakExecutionMemoryBytes,omitempty"`
	InputBytes                   *QuantileValues `json:"inputBytes,omitempty"`
	InputRecords                 *QuantileValues `json:"inputRecords,omitempty"`
	OutputBytes                  *QuantileValues `json:"outputBytes,omitempty"`
	OutputRecords                *QuantileValues `json:"outputRecords,omitempty"`
	ShuffleReadBytes             *QuantileValues `json:"shuffleReadBytes,omitempty"`
	ShuffleReadRecords           *QuantileValues `json:"shuffleReadRecords,omitempty"`
	ShuffleRemoteBytesRead       *QuantileValues `json:"shuffleRemoteBytesRead,omitempty"`
	ShuffleRemoteBytesReadToDisk *QuantileValues `json:"shuffleRemoteBytesReadToDisk,omitempty"`
	ShuffleLocalBytesRead        *QuantileValues `json:"shuffleLocalBytesRead,omitempty"`
	ShuffleFetchWaitTimeMS       *QuantileValues `json:"shuffleFetchWaitTimeMS,omitempty"`
	ShuffleWriteBytes            *QuantileValues `json:"shuffleWriteBytes,omitempty"`
	ShuffleWriteRecords          *QuantileValues `json:"shuffleWriteRecords,omitempty"`
	ShuffleWriteTimeNS           *QuantileValues `json:"shuffleWriteTimeNS,omitempty"`
	SchedulerDelayMS             *QuantileValues `json:"schedulerDelayMS,omitempty"`
	GettingResultTimeMS          *QuantileValues `json:"gettingResultTimeMS,omitempty"`
}

// QuantileValues holds the fixed SHS quantiles per metric.
type QuantileValues struct {
	Min *float64 `json:"min,omitempty"`
	P50 *float64 `json:"p50,omitempty"`
	P90 *float64 `json:"p90,omitempty"`
	P95 *float64 `json:"p95,omitempty"`
	P99 *float64 `json:"p99,omitempty"`
	Max *float64 `json:"max,omitempty"`
}

// TaskOutput is a normalized task.
type TaskOutput struct {
	TaskID              int64         `json:"taskID"`
	Index               int           `json:"index"`
	Attempt             int           `json:"attempt"`
	PartitionID         int           `json:"partitionID"`
	LaunchTime          string        `json:"launchTime"`
	DurationMS          *int64        `json:"durationMS,omitempty"`
	ExecutorID          string        `json:"executorID"`
	Host                string        `json:"host"`
	Status              string        `json:"status"`
	TaskLocality        string        `json:"taskLocality"`
	Speculative         bool          `json:"speculative"`
	SchedulerDelayMS    int64         `json:"schedulerDelayMS"`
	GettingResultTimeMS int64         `json:"gettingResultTimeMS"`
	ErrorMessage        string        `json:"errorMessage,omitempty"`
	Metrics             *MetricTotals `json:"metrics,omitempty"`
}

// TaskListOutput is one normalized SHS task page.
type TaskListOutput struct {
	Tasks      []TaskOutput `json:"tasks"`
	Offset     int          `json:"offset"`
	Length     int          `json:"length"`
	Returned   int          `json:"returned"`
	NextOffset *int         `json:"nextOffset,omitempty"`
	Note       string       `json:"note,omitempty"`
}

// ExecutorListOutput is a normalized executor page with a full summary.
type ExecutorListOutput struct {
	Executors []ExecutorOutput `json:"executors"`
	Summary   ResourceSummary  `json:"summary"`
	Meta      ListMeta         `json:"meta"`
}

// ExecutorOutput is a normalized executor. Executor logs are never returned.
type ExecutorOutput struct {
	ID                     string           `json:"id"`
	HostPort               string           `json:"hostPort"`
	IsActive               bool             `json:"isActive"`
	RDDBlocks              int              `json:"rddBlocks"`
	MemoryUsedBytes        int64            `json:"memoryUsedBytes"`
	DiskUsedBytes          int64            `json:"diskUsedBytes"`
	TotalCores             int              `json:"totalCores"`
	MaxTasks               int              `json:"maxTasks"`
	ActiveTasks            int              `json:"activeTasks"`
	FailedTasks            int              `json:"failedTasks"`
	CompletedTasks         int              `json:"completedTasks"`
	TotalTasks             int              `json:"totalTasks"`
	TotalDurationMS        int64            `json:"totalDurationMS"`
	TotalGCTimeMS          int64            `json:"totalGCTimeMS"`
	TotalInputBytes        int64            `json:"totalInputBytes"`
	TotalShuffleReadBytes  int64            `json:"totalShuffleReadBytes"`
	TotalShuffleWriteBytes int64            `json:"totalShuffleWriteBytes"`
	MaxMemoryBytes         int64            `json:"maxMemoryBytes"`
	AddTime                string           `json:"addTime,omitempty"`
	RemoveTime             string           `json:"removeTime,omitempty"`
	RemoveReason           string           `json:"removeReason,omitempty"`
	MemoryMetrics          *MemoryMetrics   `json:"memoryMetrics,omitempty"`
	PeakMemoryMetrics      map[string]int64 `json:"peakMemoryMetrics,omitempty"`
	ResourceProfileID      int              `json:"resourceProfileID"`
	IsExcluded             bool             `json:"isExcluded"`
	ExcludedInStages       []int64          `json:"excludedInStages,omitempty"`
}

// MemoryMetrics holds executor storage-memory values in bytes.
type MemoryMetrics struct {
	UsedOnHeapStorageMemoryBytes   int64 `json:"usedOnHeapStorageMemoryBytes"`
	UsedOffHeapStorageMemoryBytes  int64 `json:"usedOffHeapStorageMemoryBytes"`
	TotalOnHeapStorageMemoryBytes  int64 `json:"totalOnHeapStorageMemoryBytes"`
	TotalOffHeapStorageMemoryBytes int64 `json:"totalOffHeapStorageMemoryBytes"`
}

// SQLListOutput is one normalized SQL execution page.
type SQLListOutput struct {
	Executions   []SQLExecutionSummary `json:"executions"`
	Offset       int                   `json:"offset"`
	Length       int                   `json:"length"`
	PageReturned int                   `json:"pageReturned"`
	Matched      int                   `json:"matched"`
	Returned     int                   `json:"returned"`
	NextOffset   *int                  `json:"nextOffset,omitempty"`
	Note         string                `json:"note,omitempty"`
}

// SQLExecutionSummary is a normalized SQL execution without plans or nodes.
type SQLExecutionSummary struct {
	ExecutionID    int64   `json:"executionID"`
	Status         string  `json:"status"`
	Description    string  `json:"description,omitempty"`
	SubmissionTime string  `json:"submissionTime"`
	DurationMS     int64   `json:"durationMS"`
	RunningJobIDs  []int64 `json:"runningJobIDs"`
	SuccessJobIDs  []int64 `json:"successJobIDs"`
	FailedJobIDs   []int64 `json:"failedJobIDs"`
}

// SQLDescribeOutput is the bounded SQL plan detail.
type SQLDescribeOutput struct {
	Execution              SQLExecutionSummary `json:"execution"`
	PlanDescription        string              `json:"planDescription"`
	PlanCharacters         int                 `json:"planCharacters"`
	PlanTruncated          bool                `json:"planTruncated"`
	InitialPlanDescription *string             `json:"initialPlanDescription,omitempty"`
	InitialPlanTruncated   bool                `json:"initialPlanTruncated"`
	FinalPlanDescription   *string             `json:"finalPlanDescription,omitempty"`
	FinalPlanTruncated     bool                `json:"finalPlanTruncated"`
	Nodes                  []SQLNodeOutput     `json:"nodes"`
	NodesTruncated         bool                `json:"nodesTruncated"`
	Edges                  []SQLEdgeOutput     `json:"edges"`
	Signals                SQLPlanSignals      `json:"signals"`
}

// SQLNodeOutput is a normalized physical-plan node.
type SQLNodeOutput struct {
	NodeID              int64             `json:"nodeID"`
	NodeName            string            `json:"nodeName"`
	WholeStageCodegenID *int64            `json:"wholeStageCodegenID,omitempty"`
	Metrics             []SQLMetricOutput `json:"metrics"`
}

// SQLMetricOutput is a preformatted Spark metric.
type SQLMetricOutput struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// SQLEdgeOutput is a normalized physical-plan edge.
type SQLEdgeOutput struct {
	FromID int64 `json:"fromID"`
	ToID   int64 `json:"toID"`
}

// SQLPlanSignals holds robust operator-presence signals.
type SQLPlanSignals struct {
	NodeCount              int  `json:"nodeCount"`
	EdgeCount              int  `json:"edgeCount"`
	HasAdaptivePlan        bool `json:"hasAdaptivePlan"`
	HasAQEPlanSections     bool `json:"hasAQEPlanSections"`
	AQEInitialSectionCount int  `json:"aqeInitialSectionCount"`
	AQEFinalSectionCount   int  `json:"aqeFinalSectionCount"`
	HasExchange            bool `json:"hasExchange"`
	HasSort                bool `json:"hasSort"`
	HasBroadcast           bool `json:"hasBroadcast"`
	HasJoin                bool `json:"hasJoin"`
	HasAggregate           bool `json:"hasAggregate"`
	HasScan                bool `json:"hasScan"`
	HasReusedExchange      bool `json:"hasReusedExchange"`
}

// EnvironmentOutput is the selected, redacted environment.
type EnvironmentOutput struct {
	Runtime           *RuntimeInfo      `json:"runtime,omitempty"`
	SparkProperties   []Property        `json:"sparkProperties,omitempty"`
	HadoopProperties  []Property        `json:"hadoopProperties,omitempty"`
	SystemProperties  []Property        `json:"systemProperties,omitempty"`
	MetricsProperties []Property        `json:"metricsProperties,omitempty"`
	ClasspathEntries  []Property        `json:"classpathEntries,omitempty"`
	ResourceProfiles  []ResourceProfile `json:"resourceProfiles,omitempty"`
	TruncatedSections []string          `json:"truncatedSections,omitempty"`
}

// Property is a normalized configuration entry.
type Property struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// RuntimeInfo holds the application runtime details.
type RuntimeInfo struct {
	JavaVersion  string `json:"javaVersion"`
	JavaHome     string `json:"javaHome"`
	ScalaVersion string `json:"scalaVersion"`
}

// ResourceProfile is a redacted resource profile.
type ResourceProfile struct {
	ID                int            `json:"id"`
	ExecutorResources map[string]any `json:"executorResources"`
	TaskResources     map[string]any `json:"taskResources"`
}

// StreamingOutput is the DStreams view envelope.
type StreamingOutput struct {
	Available      bool                 `json:"available"`
	Kind           string               `json:"kind"`
	View           string               `json:"view"`
	Message        string               `json:"message,omitempty"`
	Statistics     *StreamingStatistics `json:"statistics,omitempty"`
	Batches        []StreamingBatch     `json:"batches,omitempty"`
	Receivers      []StreamingReceiver  `json:"receivers,omitempty"`
	Returned       int                  `json:"returned"`
	ResultsOmitted int                  `json:"resultsOmitted"`
}

// StreamingStatistics is the normalized DStreams statistics view.
type StreamingStatistics struct {
	StartTime                   string   `json:"startTime"`
	BatchDurationMS             int64    `json:"batchDurationMS"`
	NumReceivers                int      `json:"numReceivers"`
	NumActiveReceivers          int      `json:"numActiveReceivers"`
	NumInactiveReceivers        int      `json:"numInactiveReceivers"`
	NumTotalCompletedBatches    int64    `json:"numTotalCompletedBatches"`
	NumRetainedCompletedBatches int64    `json:"numRetainedCompletedBatches"`
	NumActiveBatches            int64    `json:"numActiveBatches"`
	NumProcessedRecords         int64    `json:"numProcessedRecords"`
	NumReceivedRecords          int64    `json:"numReceivedRecords"`
	AvgInputRate                *float64 `json:"avgInputRate,omitempty"`
	AvgSchedulingDelayMS        *int64   `json:"avgSchedulingDelayMS,omitempty"`
	AvgProcessingTimeMS         *int64   `json:"avgProcessingTimeMS,omitempty"`
	AvgTotalDelayMS             *int64   `json:"avgTotalDelayMS,omitempty"`
}

// StreamingBatch is a normalized DStreams batch.
type StreamingBatch struct {
	BatchID               int64  `json:"batchID"`
	BatchTime             string `json:"batchTime"`
	Status                string `json:"status"`
	BatchDurationMS       int64  `json:"batchDurationMS"`
	InputSize             int64  `json:"inputSize"`
	SchedulingDelayMS     *int64 `json:"schedulingDelayMS,omitempty"`
	ProcessingTimeMS      *int64 `json:"processingTimeMS,omitempty"`
	TotalDelayMS          *int64 `json:"totalDelayMS,omitempty"`
	NumActiveOutputOps    int    `json:"numActiveOutputOps"`
	NumCompletedOutputOps int    `json:"numCompletedOutputOps"`
	NumFailedOutputOps    int    `json:"numFailedOutputOps"`
	NumTotalOutputOps     int    `json:"numTotalOutputOps"`
	FirstFailureReason    string `json:"firstFailureReason,omitempty"`
}

// StreamingReceiver is a normalized DStreams receiver.
type StreamingReceiver struct {
	StreamID          int                  `json:"streamID"`
	StreamName        string               `json:"streamName"`
	IsActive          *bool                `json:"isActive,omitempty"`
	ExecutorID        string               `json:"executorID,omitempty"`
	ExecutorHost      string               `json:"executorHost,omitempty"`
	LastErrorTime     string               `json:"lastErrorTime,omitempty"`
	LastErrorMessage  string               `json:"lastErrorMessage,omitempty"`
	LastError         string               `json:"lastError,omitempty"`
	AvgEventRate      *float64             `json:"avgEventRate,omitempty"`
	EventRates        []StreamingEventRate `json:"eventRates"`
	EventRatesOmitted int                  `json:"eventRatesOmitted"`
}

// StreamingEventRate is one receiver rate sample.
type StreamingEventRate struct {
	BatchTimeMS     int64   `json:"batchTimeMS"`
	EventsPerSecond float64 `json:"eventsPerSecond"`
}
