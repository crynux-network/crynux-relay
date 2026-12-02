package config

type TaskConfig struct {
	ResultMaxUncompressedBytes int64                `mapstructure:"result_max_uncompressed_bytes"`
	Whitelist                  TaskWhitelistConfig  `mapstructure:"whitelist"`
	Validation                 TaskValidationConfig `mapstructure:"validation"`
	History                    TaskHistoryConfig    `mapstructure:"history"`
	Batch                      TaskBatchConfig      `mapstructure:"batch"`
	Matching                   TaskMatchingConfig   `mapstructure:"matching"`
	Schema                     TaskSchemaConfig     `mapstructure:"schema"`
	Pricing                    TaskPricingConfig    `mapstructure:"pricing"`
	Timeout                    TaskTimeoutConfig    `mapstructure:"timeout"`
}

type TaskWhitelistConfig struct {
	TaskWhitelistEnabled     bool   `mapstructure:"task_whitelist_enabled"`
	ModelWhitelistEnabled    bool   `mapstructure:"model_whitelist_enabled"`
	NodeNameWhitelistEnabled bool   `mapstructure:"node_name_whitelist_enabled"`
	MinimumNodeNameNumber    uint64 `mapstructure:"minimum_node_name_number"`
}

type TaskValidationConfig struct {
	DistanceThreshold                 uint64  `mapstructure:"distance_threshold"`
	VideoDistanceMeanThreshold        float64 `mapstructure:"video_distance_mean_threshold"`
	VideoDistanceMaxThreshold         uint64  `mapstructure:"video_distance_max_threshold"`
	VideoAudioDistanceThreshold       uint64  `mapstructure:"video_audio_distance_threshold"`
	VideoUploadAudioDistanceThreshold *uint64 `mapstructure:"video_upload_audio_distance_threshold"`
	PassiveSlashMode                  *bool   `mapstructure:"passive_slash_mode"`
}

type TaskHistoryConfig struct {
	TaskTracingDurationDays uint64 `mapstructure:"task_tracing_duration_days"`
	HistoryRetentionDays    uint64 `mapstructure:"history_retention_days"`
	HistoryCleanupBatchSize int    `mapstructure:"history_cleanup_batch_size"`
}

type TaskBatchConfig struct {
	BatchCreateMaxItems   int `mapstructure:"batch_create_max_items"`
	BatchStatusMaxItems   int `mapstructure:"batch_status_max_items"`
	BatchValidateMaxItems int `mapstructure:"batch_validate_max_items"`
	BatchAbortMaxItems    int `mapstructure:"batch_abort_max_items"`
}

type TaskMatchingConfig struct {
	BatchSize           int     `mapstructure:"batch_size"`
	TickIntervalSeconds float64 `mapstructure:"tick_interval_seconds"`
}

type TaskSchemaConfig struct {
	StableDiffusionInference    string `mapstructure:"stable_diffusion_inference"`
	GPTInference                string `mapstructure:"gpt_inference"`
	StableDiffusionFinetuneLora string `mapstructure:"stable_diffusion_finetune_lora"`
	VideoInference              string `mapstructure:"video_inference"`
}

type TaskPricingConfig struct {
	BaseVRAM                                  uint64                `mapstructure:"base_vram"`
	DefaultLLMMaxNewTokens                    uint64                `mapstructure:"default_llm_max_new_tokens"`
	QueuedTaskPrioritySnapshotIntervalSeconds uint64                `mapstructure:"queued_task_priority_snapshot_interval_seconds"`
	Calibration                               TaskCalibrationConfig `mapstructure:"calibration"`
}

type TaskCalibrationConfig struct {
	InitialSDOverheadSeconds               float64 `mapstructure:"initial_sd_overhead_seconds"`
	InitialSecondsPerSDPixelStep           float64 `mapstructure:"initial_seconds_per_sd_pixel_step"`
	InitialVideoOverheadSeconds            float64 `mapstructure:"initial_video_overhead_seconds"`
	InitialSecondsPerVideoUnit             float64 `mapstructure:"initial_seconds_per_video_unit"`
	InitialLLMConstantSeconds              float64 `mapstructure:"initial_llm_constant_seconds"`
	InitialLLMSecondsPerInputByte          float64 `mapstructure:"initial_llm_seconds_per_input_byte"`
	InitialLLMSecondsPerOutputToken        float64 `mapstructure:"initial_llm_seconds_per_output_token"`
	InitialLLMModelSwitchSeconds           float64 `mapstructure:"initial_llm_model_switch_seconds"`
	InitialLLMSecondsPerImage              float64 `mapstructure:"initial_llm_seconds_per_image"`
	InitialLLMSecondsPerMegapixel          float64 `mapstructure:"initial_llm_seconds_per_megapixel"`
	CalibrationAlpha                       float64 `mapstructure:"calibration_alpha"`
	CalibrationRegularization              float64 `mapstructure:"calibration_regularization"`
	CalibrationMaxPositiveResidualMultiple float64 `mapstructure:"calibration_max_positive_residual_multiple"`
	CalibrationWarmupSuccessSamples        uint64  `mapstructure:"calibration_warmup_success_samples"`
	CalibrationFlushIntervalSeconds        uint64  `mapstructure:"calibration_flush_interval_seconds"`
}

type TaskTimeoutConfig struct {
	DefaultQueueTimeoutSeconds  uint64                     `mapstructure:"default_queue_timeout_seconds"`
	MaxQueueTimeoutSeconds      uint64                     `mapstructure:"max_queue_timeout_seconds"`
	AppValidationTimeoutSeconds uint64                     `mapstructure:"app_validation_timeout_seconds"`
	ResultUploadTimeoutSeconds  uint64                     `mapstructure:"result_upload_timeout_seconds"`
	ScanBatchSize               int                        `mapstructure:"scan_batch_size"`
	Execution                   TaskExecutionTimeoutConfig `mapstructure:"execution"`
}

type TaskExecutionTimeoutConfig struct {
	TimeoutMultiplier float64                      `mapstructure:"timeout_multiplier"`
	SD                ExecutionTimeoutBoundsConfig `mapstructure:"sd"`
	LLM               ExecutionTimeoutBoundsConfig `mapstructure:"llm"`
	Video             ExecutionTimeoutBoundsConfig `mapstructure:"video"`
}

type ExecutionTimeoutBoundsConfig struct {
	MinExecutionTimeoutSeconds uint64 `mapstructure:"min_execution_timeout_seconds"`
	MaxExecutionTimeoutSeconds uint64 `mapstructure:"max_execution_timeout_seconds"`
}
