# Monitoring

This document specifies the Prometheus metrics exposed by Relay, the forensic lifecycle fields that back them, and the AWS-managed scrape, storage, dashboard, and alerting deployment.

## Metrics Endpoint

Relay MUST serve Prometheus metrics at `GET /metrics` on a dedicated HTTP port that is separate from the public API port. The endpoint MUST expose only the Relay application metrics defined in this document from a dedicated Prometheus registry.

Configuration:

| Key | Type | Meaning |
|-----|------|---------|
| `metrics.enabled` | bool | Enables the metrics server and the gauge collector. |
| `metrics.port` | string | Port for the metrics HTTP server. Required when metrics are enabled. |
| `metrics.vram_tiers` | list of integers | Ascending VRAM tier boundaries in GB used for the `vram_tier` label. Required when metrics are enabled. |
| `metrics.task_execution_timeout_buckets` | list of integers | Ascending histogram bucket upper bounds in seconds for `relay_task_execution_timeout_seconds`. Required when metrics are enabled. |

The metrics port MUST NOT be exposed publicly. It MUST be reachable only from inside the VPC through security group rules.

## Label Derivation

Metric labels MUST stay low-cardinality. Per-node breakdowns stay in the database and MUST NOT appear as metric labels.

| Label | Derivation |
|-------|-----------|
| `task_type` | `sd`, `llm`, `sd_ft_lora`, or `video` from the task type enum. |
| `creator` | The task creator address. Creators are whitelist-controlled, so cardinality is bounded. |
| `vram_tier` | The task `MinVRAM` mapped to the configured `metrics.vram_tiers` boundaries, producing labels `0-8`, `8-16`, ..., `48+`. Raw VRAM values MUST NOT be used as labels. For model download metrics, the mapped value is the demand group VRAM requirement stored on the download selection record. |
| `hf_model_id` | The Hugging Face repository of a model file held by a node. Cardinality is bounded because the `relay_model_nodes` gauge exports only the top 50 repositories by on-disk node count. |
| `state` | Model holding state on a node: `on_disk` or `in_memory`. |
| `gpu` | The exact `RequiredGPU` name for GPU-pinned tasks, `any` otherwise. |
| `reason` | Task abort reason: `none`, `timeout`, `queue_timeout`, `execution_timeout`, `model_download_failed`, `incorrect_result`, `task_fee_too_low`, `group_timeout`, `error_reported`, `creator_cancelled`, `creator_validation_timeout`, or `result_upload_timeout`. |
| `status` (aborted task) | The task status enum name at the moment of the abort: `TaskQueued`, `TaskParametersUploaded`, `TaskErrorReported`, `TaskScoreReady`, `TaskValidated`, or `TaskGroupValidated`. `TaskStarted` is split by `delivered_time` into `TaskStartedDelivered` and `TaskStartedUndelivered`. The status and reason together MUST identify queue, execution, creator-validation, and result-upload expiration. |
| `status` (terminal task) | Terminal status: `success`, `group_success`, `group_refund`, or `invalidated`. |
| `status` (node) | Node status: `quit`, `available`, `busy`, `pending_pause`, `pending_quit`, or `paused`. |
| `event` | Node lifecycle event: `join`, `quit`, `kickout`, `slash`, `health_excluded`, or `health_recovered`. |

## Counters and Histograms

Counters and histograms MUST be incremented at the task and node state transition points after the corresponding database transaction commits.

| Metric | Type | Labels | Increment point |
|--------|------|--------|-----------------|
| `relay_tasks_created_total` | counter | `task_type`, `creator`, `vram_tier` | `CreateTask` succeeds. |
| `relay_tasks_dispatched_total` | counter | `task_type` | `SetTaskStatusStarted` succeeds. |
| `relay_tasks_delivered_total` | counter | none | The selected node fetches the task for the first time and `delivered_time` is recorded. |
| `relay_tasks_error_reported_total` | counter | none | `SetTaskStatusErrorReported` succeeds. |
| `relay_tasks_terminal_total` | counter | `status`, `task_type`, `vram_tier` | Task reaches `TaskEndSuccess`, `TaskEndGroupSuccess`, `TaskEndGroupRefund`, or `TaskEndInvalidated`. |
| `relay_tasks_aborted_total` | counter | `reason`, `status`, `task_type`, `vram_tier` | `SetTaskStatusEndAborted` succeeds. The `status` label carries the task status before the abort. |
| `relay_task_queue_wait_seconds` | histogram | `task_type`, `vram_tier` | Observes `StartTime - CreateTime` on dispatch. Buckets: 1, 2, 5, 10, 30, 60, 120, 300, 600, 1800. |
| `relay_task_execution_seconds` | histogram | `task_type`, `vram_tier` | Observes `ScoreReadyTime - StartTime` on score submission. Buckets: 5, 10, 30, 60, 120, 300, 600, 1200, 1800, 3600. |
| `relay_task_execution_timeout_seconds` | histogram | `task_type`, `vram_tier` | Observes the execution-stage Timeout stored on the task at dispatch. MUST be observed only after the `TaskStarted` transaction commits. Buckets MUST be taken from `metrics.task_execution_timeout_buckets`. |
| `relay_task_priority` | histogram | `task_type`, `vram_demand` | Observes immutable task priority when task creation succeeds. |
| `relay_node_selection_candidates` | histogram | `task_type`, `vram_tier`, `gpu` | Observes the final candidate pool size on every node selection attempt in the matching round, including 0 for the empty-pool branch. Buckets: 0, 1, 2, 5, 10, 20, 50, 100, 200. |
| `relay_node_health_penalties_total` | counter | none | `ApplyHealthPenalty` succeeds. |
| `relay_node_events_total` | counter | `event` | Node join, quit, kickout, or slash completes. `health_excluded` increments when a timeout abort commits and newly sets `health_excluded`. `health_recovered` increments when task start commits and clears `health_excluded`. Join reset of exclusion MUST NOT increment `health_recovered`. |
| `relay_model_downloads_dispatched_total` | counter | `task_type`, `vram_tier` | The model distribution controller commits a download selection record together with its `DownloadModel` event. The `task_type` label carries the latest demanding task type of the demand group. |
| `relay_model_downloads_completed_total` | counter | `vram_tier` | A pending download selection transitions to `completed` because the node's on-disk model set contains the model. The transition is detected on the controller round following the node's model report, so completion observations lag the report by at most one controller interval. |
| `relay_model_downloads_expired_total` | counter | `vram_tier` | A pending download selection transitions to `expired` at the download deadline without completion. |
| `relay_task_result_download_bytes_total` | counter | `task_type` | Whole-task result bytes streamed by `GET /v1/inference_tasks/:task_id_commitment/results` (`task_type` is `sd`, `llm`, or `video`). |

`relay_tasks_aborted_total` MUST preserve the exact timeout reason. `TaskAbortQueueTimeout`, `TaskAbortExecutionTimeout`, `TaskAbortTimeout`, `TaskAbortCreatorValidationTimeout`, and `TaskAbortResultUploadTimeout` MUST NOT be combined into one generic timeout series. Fee and QoS dashboards MUST use both `reason` and prior `status` to distinguish responsibility.

## Execution Parameter Metrics

Relay MUST expose these in-memory execution parameter metrics:

| Metric | Labels | Base-unit value |
|---|---|---|
| `relay_task_pricing_sd_overhead_seconds` | `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `vram_demand` | Aggregate SD overhead seconds for an initialized aggregate pricing key |
| `relay_task_pricing_seconds_per_sd_pixel_step` | `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `vram_demand` | Aggregate SD seconds per pixel-step for an initialized aggregate pricing key |
| `relay_task_pricing_video_overhead_seconds` | `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `vram_demand` | Aggregate video overhead seconds for an initialized aggregate pricing key |
| `relay_task_pricing_seconds_per_video_unit` | `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `vram_demand` | Aggregate video seconds per pixel-frame-step unit for an initialized aggregate pricing key |
| `relay_task_pricing_llm_coefficient` | `coefficient`, `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `vram_demand` | Aggregate LLM coefficient; `coefficient` MUST be `constant`, `text_input`, `output`, `model_switch`, `image_count`, or `image_megapixel` |
| `relay_gpu_execution_sd_overhead_seconds` | `task_type`, `gpu_name`, `gpu_vram`, `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `min_vram_requirement`, `max_vram_requirement` | SD overhead seconds for one calibration key |
| `relay_gpu_execution_seconds_per_sd_pixel_step` | `task_type`, `gpu_name`, `gpu_vram`, `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `min_vram_requirement`, `max_vram_requirement` | SD seconds per pixel-step for one calibration key |
| `relay_gpu_execution_video_overhead_seconds` | `task_type`, `gpu_name`, `gpu_vram`, `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `min_vram_requirement`, `max_vram_requirement` | Video overhead seconds for one calibration key |
| `relay_gpu_execution_seconds_per_video_unit` | `task_type`, `gpu_name`, `gpu_vram`, `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `min_vram_requirement`, `max_vram_requirement` | Video seconds per pixel-frame-step unit for one calibration key |
| `relay_gpu_execution_llm_coefficient` | `coefficient`, `task_type`, `gpu_name`, `gpu_vram`, `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `min_vram_requirement`, `max_vram_requirement` | LLM coefficient for one calibration key |
| `relay_gpu_execution_calibration_samples` | `task_type`, `gpu_name`, `gpu_vram`, `model_name`, `dtype`, `required_model_files_hash`, `quantization_config_hash`, `min_vram_requirement`, `max_vram_requirement` | Cumulative successful samples for one calibration key |

The LLM `constant` coefficient MUST use seconds, `text_input` MUST use seconds per input byte, `output` MUST use seconds per output token, `model_switch` MUST use seconds per switch, `image_count` MUST use seconds per image, and `image_megapixel` MUST use seconds per megapixel. Sample count MUST NOT be used as a cross-GPU aggregation weight.

Prometheus output MUST remain in these base units. Grafana MUST multiply the LLM text input and output coefficients by `5000` and label them seconds per 5,000 input bytes and seconds per 5,000 output tokens. Grafana MUST display model switch, image count, and image megapixel coefficients without unit conversion. Grafana MUST display the SD and video overhead coefficients in seconds without unit conversion. Grafana MUST multiply the SD pixel-step coefficient by `512 * 512` and label it seconds per 512×512 image-step. Grafana MUST multiply the video unit coefficient by `832 * 480` and label it seconds per 832×480 frame-step.

The `required_model_files_hash` label MUST be the lowercase hexadecimal encoding of the 32-byte `RequiredModelFilesHash`. The `quantization_config_hash` label MUST be the lowercase hexadecimal encoding of the 32-byte `QuantizationConfigHash`.

An aggregate pricing key is initialized only when at least one ready record qualifies for it. An initialized aggregate pricing key whose ready record count becomes zero MUST remain exposed with the configured `initial` parameters. Aggregate metrics MUST NOT expose series for a key that has never been initialized.

GPU parameter grouping MUST use the complete model execution calibration key. `min_vram_requirement` and `max_vram_requirement` MUST expose the minimum and maximum task `MinVRAM` observed across valid samples on each series. When either label of a GPU record changes, Relay MUST remove every series of the previous label set before publishing the new series. Model architecture, scheduler, and auxiliary models MUST NOT be metric dimensions.

The average candidate pool size for a task class is the PromQL expression `rate(relay_node_selection_candidates_sum[5m]) / rate(relay_node_selection_candidates_count[5m])` grouped by labels; Relay MUST NOT compute averages itself.

## Gauge Collector

When metrics are enabled, Relay MUST run a gauge collector goroutine on a 30-second tick that refreshes the following gauges from database queries:

| Metric | Labels | Value |
|--------|--------|-------|
| `relay_task_queue_depth` | none | Count of tasks in `TaskQueued` status. |
| `relay_nodes` | `status` | Count of nodes per node status. Every status label MUST be set on every tick, including zero values. |
| `relay_nodes_failing_30m` | none | Count of distinct `selected_node` values on tasks with `TaskEndAborted`, a node-attributed timeout (`TaskAbortExecutionTimeout`, `TaskAbortTimeout`, or `TaskAbortResultUploadTimeout`), and an update time within the last 30 minutes. `TaskAbortCreatorValidationTimeout` MUST NOT contribute. |
| `relay_nodes_alive` | none | Count of nodes with `last_seen_time` within the last 2 minutes. |
| `relay_model_nodes` | `hf_model_id`, `state` | Distinct node counts per Hugging Face repository: `on_disk` counts nodes with any model file of the repository in `node_models`, `in_memory` counts nodes whose in-memory model contains any model file of the repository. On every tick, all series of this gauge MUST be replaced with the top 50 repositories ranked by on-disk node count descending, breaking ties by in-memory node count descending and then by repository ascending; repositories outside the top 50 MUST be removed. |

A query failure for one gauge MUST be logged and MUST NOT prevent the other gauges from refreshing.

The `relay_node_selection_empty_pool_tasks` gauge (labels `task_type`, `vram_tier`, `gpu`) is owned by the matching scheduler instead of the gauge collector. At the end of every matching round, Relay MUST replace all series of this gauge with the number of queued tasks per label tuple whose candidate pool was empty in that round, so each queued task counts exactly once per round regardless of how many rounds it stays queued. Label tuples with no empty-pool task in the round MUST be removed.

## Delivery and Last-Seen Tracking

### Task `delivered_time`

The `inference_tasks` table carries a nullable `delivered_time` column recording the first time the selected node fetched the task.

When `GET /v1/inference_tasks/:task_id_commitment` is called by a signer equal to the task's `selected_node` and `delivered_time` is null, Relay MUST set `delivered_time` with a single conditional UPDATE (`WHERE delivered_time IS NULL`) so concurrent fetches record the delivery exactly once, and MUST increment `relay_tasks_delivered_total` only when the UPDATE changes a row. A `delivered_time` write failure MUST be logged and MUST NOT fail the task fetch request.

`delivered_time` distinguishes tasks the node never fetched from tasks the node fetched but never finished.

### Node task status

`GET /v2/node/:address/task` returns only `data.task_id_commitment` and the numeric `data.status`. A current-task poll reads both in one database snapshot. Both fields are null when there is no current task. With the optional `task_id_commitment` query parameter, Relay returns that task only to its selected node. A missing task returns the validation error `Task not found`. This lookup does not refresh node liveness. Neither query loads task arguments or records delivery.

Both forms require `timestamp` and `signature` query parameters. The node signs the canonical object containing `action` (the constant `get_node_task`), `address`, and, only for a specific task, `task_id_commitment`. The signing address MUST match the path address.

### Node `last_seen_time`

The `nodes` table carries a nullable `last_seen_time` column recording the last time the node polled Relay for its current task.

`GET /v1/node/:address/task` and `GET /v2/node/:address/task` without a task ID MUST refresh `last_seen_time`. Nodes poll every second, so the database write MUST be throttled through an in-memory per-node map to at most one write per node per 60 seconds. A `last_seen_time` write failure MUST be logged and MUST NOT fail the poll request.

## Source Files

| File | Responsibility |
|------|----------------|
| `metrics/metrics.go` | Metric definitions, dedicated registry, label derivation helpers, metrics HTTP server |
| `metrics/collector.go` | 30-second gauge collector |
| `service/task_status.go` | Task transition counters and histograms, `MarkTaskDelivered`, `health_excluded` and `health_recovered` node event counters |
| `service/select_nodes.go` | Node selection candidate pool metrics |
| `service/qos.go` | Health penalty counter |
| `service/node.go` | Node join, quit, kickout, and slash event counters |
| `service/model_distribution.go` | Model download dispatch, completion, and expiration counters |
| `service/node_last_seen.go` | Throttled node `last_seen_time` refresh |
| `api/v1/inference_tasks/get_task_by_id.go` | Task delivery recording on node fetch |
| `api/v1/nodes/get_node_task.go`, `api/v2/nodes/get_node_task.go` | Node last-seen refresh on task poll |
| `migrate/migrations/m_20260712.go` | `delivered_time` and `last_seen_time` columns |
| `migrate/migrations/m_20260717.go` | `min_vram` column on `node_model_download_selections` |
| `migrate/migrations/m_20260817.go` | Frozen task model configuration and model-keyed calibration schema |
| `migrate/migrations/m_20261118.go` | `video_units` on `inference_tasks`, video execution calibration columns, and `video_task_count` on `node_incentives` |
