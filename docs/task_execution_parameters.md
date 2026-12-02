# Task Execution Parameters

This document specifies the execution-time parameters that Relay derives from completed SD, video, and LLM tasks. These parameters estimate execution duration only. They MUST NOT determine result correctness, validation, consensus, fee settlement, or slashing.

## Workload Fields

For SD tasks, Relay MUST compute:

```
sd_units = num_images_per_prompt * image_width * image_height * steps
```

One SD unit is one pixel executed for one step. Relay MUST store this integer as `SDUnits` when the task is created.

For video tasks, Relay MUST compute:

```
video_units = resolved_width * resolved_height * num_frames * steps
```

When `width` or `height` is omitted in `task_config`, Relay MUST decode dimensions from the first supplied conditioning image data URL (`image`, `last_image`, `keyframes[0].image`, or the first image item in `references`), or use `832` by `480` when no conditioning image is supplied. Relay MUST store this integer as `VideoUnits` when the task is created, and MUST fit `video_overhead_seconds + seconds_per_video_unit * VideoUnits` using the same two-dimensional exponentially weighted ridge least-squares state and validation-confirmed sample triggers (`TaskValidated`, `TaskGroupValidated`, `TaskEndGroupRefund`) as SD tasks.

For LLM tasks, Relay MUST inspect canonical `messages`, `tools`, and `template_args` at creation. Relay MUST replace each `{"type":"image","base64":"..."}` block with the same block without `base64`, preserve text, roles, tools, template arguments, and image placeholder structure, encode the result as deterministic UTF-8 JSON, and store its byte length as `LLMTextInputBytes`. Relay MUST store the number of image blocks as `LLMImageCount` and the sum of decoded `width * height` values as `LLMImagePixels`.

Relay MUST decode image dimensions for registered JPEG, PNG, GIF, and WebP input. Invalid base64, an unsupported or unreadable image, a non-positive dimension, or `uint64` pixel accumulation overflow MUST reject task creation as an invalid task argument. Relay MUST NOT replace an invalid image workload with zero.

For LLM tasks, Relay MUST also resolve `max_new_tokens` at creation from an explicit `generation_config.max_new_tokens` value or the configured default, and MUST store that integer as `LLMMaxNewTokens`. SD, video, and SDFT LoRA tasks MUST store `LLMMaxNewTokens` as null.

Relay MUST use stored workload fields in every later estimate and calibration update. Relay MUST use the stored `LLMMaxNewTokens` in every later estimate and Timeout calculation. Relay MUST NOT parse mutable `TaskArgs` again for these values.

For `TaskTypeSD`, `TaskTypeLLM`, and `TaskTypeVideo` tasks, Relay MUST require TaskArgs `dtype`. Relay MUST accept `float16`, `bfloat16`, and `float32` case-insensitively and MUST store the lowercased value on `inference_tasks`. Missing, empty, `auto`, and any other value MUST reject task creation. `TaskTypeSDFTLora` tasks MUST NOT use a TaskArgs `dtype` field.

At creation Relay MUST extract and store the normalized base `model_name`, the stored `dtype`, and `QuantizationConfigHash`. `QuantizationConfigHash` MUST be the SHA-256 of the canonical JSON of the complete `quantization_config` of the TaskArgs, and a missing `quantization_config` MUST hash the canonical JSON `null`. These fields MUST remain unchanged for the task lifetime. Node score submission MAY include a signed `execution_dtype` for signature compatibility. Relay MUST ignore `execution_dtype` for every business-logic path, including calibration selection, Timeout calculation, queue pricing, and tracing.

An LLM calibration sample MUST use the actual `usage.completion_tokens` from the uploaded `0.json`. Relay MUST accept this value only after the SHA-256 hash of the complete uploaded JSON equals the task's validated `Score`. A missing, incorrectly typed, negative, or otherwise invalid completion-token value MUST cause Relay to log a structured error and skip that calibration sample without changing validation, upload, fee, QoS, or terminal-state processing.

## GPU Parameter Identity

Relay MUST maintain at most one parameter record for each exact `(TaskType, GPUName, GPUVram, ModelName, DType, RequiredModelFilesHash, QuantizationConfigHash)` key. `DType` MUST be one of `float16`, `bfloat16`, and `float32`, stored lowercased. Each model file entry in the set MUST carry a 40-character lowercase hexadecimal commit `revision`. `RequiredModelFilesHash` MUST be the SHA-256 of the sorted concatenation of the 32-byte SHA-256 `ModelFileHash` values of those exact model files (`ExecutionModelFileHashes` after task start, or `RequiredModelFileHashes` before task start), covering the base model and any SD or video `components` while excluding LoRA. Different commit revisions produce different `RequiredModelFilesHash` values and MUST be treated as distinct model configurations. `ModelName` is stored for readability and metric labeling alongside `(TaskType, RequiredModelFilesHash, DType, QuantizationConfigHash)`. The record MUST contain:

- SD `overhead_seconds`.
- SD `seconds_per_sd_pixel_step`.
- SD formula version.
- Video `video_overhead_seconds`.
- Video `seconds_per_video_unit`.
- Video formula version.
- LLM `constant_seconds`.
- LLM `seconds_per_input_byte`.
- LLM `seconds_per_output_token`.
- LLM `model_switch_seconds`.
- LLM `seconds_per_image`.
- LLM `seconds_per_megapixel`.
- LLM formula version.
- Independent SD, video, and LLM cumulative successful-sample counts.
- The persisted SD and video two-dimensional weighted least-squares matrices.
- The persisted LLM six-dimensional weighted least-squares matrices.
- The minimum and maximum task `MinVRAM` observed across valid samples in the record.

Each valid sample MUST update both VRAM bounds without creating another row for a different `MinVRAM`. Model architecture, scheduler, and LoRA MUST NOT be calibration-key fields.

## Execution GPU Snapshot

After the transaction that moves a task to `TaskStarted` commits, Relay MUST write the selected node's already-loaded `GPUName` and `GPUVram` to an independent in-memory execution GPU snapshot keyed by `TaskIDCommitment`. Relay MUST use the same node data already loaded by matching and MUST NOT add a node, task, or calibration database query for this write.

The execution GPU snapshot store MUST remain enabled when task tracing is disabled. It MUST NOT use `task.history.task_tracing_duration_days`.

Calibration MUST use the snapshot that records the GPU variant at execution start. If the snapshot is absent, Relay MUST skip the sample. Relay MUST NOT read the selected node's current row as a replacement. A missing snapshot MUST NOT affect task execution, validation, result upload, fees, QoS, or terminal-state processing.

Relay MUST remove a snapshot after the task can no longer provide a calibration sample. For an LLM `TaskEndGroupRefund`, Relay MUST retain the snapshot until a same-score group result supplies verified completion tokens or the group can no longer supply them. Background cleanup MUST remove snapshots older than the maximum remaining lifecycle after `TaskStarted`:

```
max(task.timeout.execution.{sd,llm,video}.max_execution_timeout_seconds)
    + task.timeout.app_validation_timeout_seconds
    + task.timeout.result_upload_timeout_seconds
```

SDFT LoRA MUST NOT write an execution GPU calibration snapshot and MUST NOT update SD, video, or LLM execution parameters.

## Valid Calibration Samples

Actual execution duration MUST be:

```
actual_execution_seconds = ScoreReadyTime - StartTime
```

SD and video calibration MUST use only these validation-confirmed outcomes:

- A single task entering `TaskValidated`.
- Each group task entering `TaskGroupValidated`.
- Each matching duplicate entering `TaskEndGroupRefund`.

LLM calibration MUST occur only after verified result upload:

- A task entering `TaskEndSuccess` after its uploaded JSON hash matches its validated score.
- A task entering `TaskEndGroupSuccess` after the same verification.
- A `TaskEndGroupRefund` task whose score equals that successful group upload's score. This sample MUST use the refund task's own input bytes, execution duration, and execution GPU snapshot and MUST reuse only the verified completion-token count.

If the group representative does not upload a verified result, `TaskEndGroupRefund` tasks MUST NOT provide LLM samples. A refund task with a different score MUST NOT use the uploaded completion-token count.

`TaskEndInvalidated`, `TaskEndAborted`, `TaskErrorReported`, failed validation, execution timeout, and any task without verifiable LLM completion tokens MUST NOT update execution parameters, sample counts, or SD, video, or LLM fitting matrices.

## Parameter Updates

For SD, Relay MUST fit:

```
actual_execution_seconds =
    overhead_seconds
    + seconds_per_sd_pixel_step * SDUnits
```

For video, Relay MUST fit:

```
actual_execution_seconds =
    video_overhead_seconds
    + seconds_per_video_unit * VideoUnits
```

For LLM, Relay MUST fit:

```
actual_execution_seconds =
    constant_seconds
    + seconds_per_input_byte * text_input_bytes
    + seconds_per_output_token * actual_completion_tokens
    + model_switch_seconds * model_switched
    + seconds_per_image * image_count
    + seconds_per_megapixel * (image_pixels / 1000000)
```

Relay MUST update the SD and video two-dimensional and LLM six-dimensional `XᵀX` and `Xᵀy` state by multiplying prior state by `1 - calibration_alpha` and adding the new sample contribution multiplied by `calibration_alpha`. The ridge equation MUST add `regularization * configured_initial_parameters` to `Xᵀy` and `regularization` to the matrix diagonal. Relay MUST solve a temporary scaled copy of the regularized equation. Each dimension's scale MUST be the positive square root of its regularized diagonal entry; Relay MUST divide the corresponding matrix row and column and the corresponding `Xᵀy` entry by that scale, then divide the solved coefficient by the same scale to restore the coefficient to its base unit. A diagonal entry that cannot produce a positive finite scale MUST make the solve fail. The scaling MUST NOT modify the persisted `XᵀX` or `Xᵀy` state: SD pixel-step work MUST remain measured in `SDUnits`, video pixel-frame-step work MUST remain measured in `VideoUnits`, LLM text input MUST remain measured in bytes, output in tokens, image count in images, and image size in megapixels. Unobserved LLM image or model-switch dimensions MUST therefore remain at their configured positive initial values. All fitted coefficients MUST be non-negative. When the current predicted execution seconds is greater than `0`, a sample's positive residual above the configured maximum residual multiple MUST be truncated before it updates shared parameters. When the current predicted execution seconds is not greater than `0`, Relay MUST NOT truncate that sample. The current predicted execution seconds MUST be the complete prediction from every coefficient in that task type's formula. Relay MUST solve for finite coefficients from the updated matrices before committing the sample. If the solve fails or any coefficient is not finite, Relay MUST leave the previous coefficients, matrices, and successful-sample count unchanged.

`calibration_alpha` MUST be greater than `0` and less than `1`. SD, video, and LLM exponentially weighted least squares MUST use the same configured value.

Every runtime configuration template MUST explicitly define under `task.pricing.calibration` positive SD and video initial overheads, positive SD, video, and LLM initial parameters (`initial_video_overhead_seconds` and `initial_seconds_per_video_unit` for video), `calibration_warmup_success_samples`, a one-hour calibration flush interval, regularization, and the maximum positive residual multiple. LLM warmup samples MUST be at least `3`. Missing or invalid values MUST prevent Relay startup.

## Initialization, Readiness, and Parameter Selection

A calibration record is ready for its task type only when its cumulative successful-sample count reaches `calibration_warmup_success_samples` and its record uses the current formula version of that task type:

- SD: `SDSuccessSamples >= calibration_warmup_success_samples` and `SDFormulaVersion` equals the current SD formula version. Full rank across both SD dimensions MUST NOT be required.
- Video: `VideoSuccessSamples >= calibration_warmup_success_samples` and `VideoFormulaVersion` equals the current video formula version. Full rank across both video dimensions MUST NOT be required.
- LLM: `LLMSuccessSamples >= calibration_warmup_success_samples` and `LLMFormulaVersion` equals the current LLM formula version. Full rank across all six LLM dimensions MUST NOT be required.

Relay restart MUST produce the same readiness decision from persisted sample counts and formula versions.

Every runtime estimation path — queue priority pricing, the public execution-time coefficients APIs, dispatch execution Timeout, and dispatch estimated completion time — MUST select only ready calibration records whose `(TaskType, ModelName, DType, RequiredModelFilesHash, QuantizationConfigHash)` matches the target model execution configuration exactly. Unready records MUST NOT be used in any estimation path. Records from any other model configuration, `dtype`, quantization configuration, or commit revision MUST NOT be selected.

Relay MUST apply one unified hardware selection rule across all estimation paths:

1. **Specific GPU `(gpu_name, gpu_vram)`** (dispatch execution `Timeout`, dispatch `EstimatedCompletionTime`, task creation with `RequiredGPU`, and the public execution-time API in `gpu_name` + `gpu_vram` mode):
   - When the exact `(gpu_name, gpu_vram)` record for the exact model configuration is ready, Relay MUST use that record's coefficients (`ColdStart = false`).
   - Otherwise (`ColdStart = true`), Relay MUST use the configured `initial` parameters. Records of other `GPUName` or `GPUVram` values MUST NOT be used for a specific GPU.
   - The lookup MUST read the exact record by its full calibration key with O(1) complexity and MUST NOT iterate other calibration records.
2. **Minimum VRAM `min_vram`** (task creation without `RequiredGPU` and the public execution-time API in `min_vram` mode):
   - Relay MUST select all ready records with `GPUVram >= min_vram` for the exact model configuration. When one or more such ready records exist, Relay MUST compute the equal-weight arithmetic mean of their coefficients.
   - When no such ready record exists, Relay MUST use the configured `initial` parameters.
   - The selection MUST iterate only the records of the exact model configuration and MUST NOT iterate records of other model configurations.

Cumulative successful-sample counts MUST NOT be used as aggregation weights. Configured `initial` values MUST NOT increase a target GPU variant's own successful-sample count and MUST NOT populate its own SD, video, or LLM fitting matrices.

## Cache, Persistence, and Metrics

Relay MUST persist GPU execution parameter records in the `gpu_execution_calibrations` table. Each row MUST store the calibration-key `dtype` as a concrete lowercased value. Runtime selection MUST match that `dtype` exactly and MUST NOT treat any value as a wildcard.

Relay MUST load all persisted GPU execution parameter records once at startup. Runtime reads and updates MUST use the in-memory cache. Task creation, candidate filtering, node selection, dispatch, and execution-time calculation MUST NOT query the calibration table.

The in-memory cache MUST group records by the exact model configuration `(TaskType, ModelName, DType, RequiredModelFilesHash, QuantizationConfigHash)` and, inside each group, index each record by `(GPUName, GPUVram)`. Each record MUST be stored once. Each group MUST maintain the number of its ready records and the largest `GPUVram` among its ready records. Relay MUST update these two values when a record of the group is stored at startup and when a runtime sample changes the record's readiness. A `min_vram` selection MUST return the configured `initial` parameters without iterating the group when the group has no ready record or its largest ready `GPUVram` is below `min_vram`.

Each model execution configuration group MUST be guarded by three independent locks:

- The calibration lock MUST serialize the samples of the group together with the metric publication that follows each sample.
- The metrics lock MUST serialize metric writes of the group and MUST guard the last published dynamic labels of each GPU record.
- The state lock MUST guard the GPU records, the ready summary, and the aggregate keys. Specific-GPU reads, initialized aggregate-key reads, and `min_vram` reads with no qualifying ready record MUST acquire the state lock in read mode only. Initializing an aggregate key on first use MUST acquire the state lock in write mode.

Relay MUST acquire these locks in the order calibration lock, metrics lock, state lock. Relay MUST NOT perform fitting, database access, or Prometheus operations while holding the state lock. Relay MUST NOT hold the group map lock while acquiring any group lock. Parameter reads MUST NOT acquire the calibration lock or wait for a fitting computation. Specific-GPU reads, initialized aggregate-key reads, and `min_vram` reads with no qualifying ready record MUST NOT acquire the metrics lock or wait for a metric write. Initializing an aggregate key on first use MUST release the state lock before acquiring the metrics lock to publish that aggregate's metric, so first-use initialization MAY wait for an in-progress metric write of the same group. Snapshot storage MUST use its own lock and MUST NOT be nested with any group lock.

When a persisted record has an older SD formula version, Relay MUST preserve its video and LLM coefficients, fitting state, and sample counts, reset its SD fitting state and SD sample count, initialize SD `overhead_seconds` and `seconds_per_sd_pixel_step` from required production configuration, assign the current SD formula version, and mark the record dirty for the normal flush process.

When a persisted record has an older video formula version, Relay MUST preserve its SD and LLM coefficients, fitting state, and sample counts, reset its video fitting state and video sample count, initialize `video_overhead_seconds` and `seconds_per_video_unit` from required production configuration, assign the current video formula version, and mark the record dirty for the normal flush process.

When a persisted record has an older LLM formula version, Relay MUST preserve its SD and video coefficients, fitting state, and sample counts, reset its LLM fitting state and LLM sample count, initialize all six LLM coefficients from required production configuration, assign the current LLM formula version, and mark the record dirty for the normal flush process.

Each valid sample MUST update in-memory parameters, fitting state, successful-sample count, and a dirty version. Relay MUST publish only the changed GPU record series and the changed aggregate series for each sample. Relay MUST perform a full reset and republish of calibration metrics only at startup. Relay MUST batch-upsert dirty records at the configured flush interval of one hour and MUST perform one bounded flush during normal shutdown. A failed flush MUST retain dirty records for retry. A concurrent update during a flush MUST remain dirty after that flush completes.

Relay metrics MUST expose base units:

- SD overhead: seconds.
- SD pixel-step coefficient: seconds per pixel-step.
- Video overhead: seconds.
- Video unit coefficient: seconds per pixel-frame-step (`VideoUnits`).
- LLM constant: seconds.
- LLM text input coefficient: seconds per input byte.
- LLM output coefficient: seconds per output token.
- LLM model-switch coefficient: seconds per switch.
- LLM image-count coefficient: seconds per image.
- LLM image-pixel coefficient: seconds per megapixel.

The sample-count metric MUST expose cumulative successful samples by the complete calibration key. Calibration metrics MUST include the model configuration and VRAM interval labels so distinct records MUST NOT overwrite one Prometheus series. Sample counts MUST NOT be used as aggregation weights.

Grafana MUST display the LLM text input and output coefficients as seconds per 5,000 units by multiplying the base metrics by `5000`. The model-switch, image-count, and image-megapixel coefficients MUST be displayed in their base units. Grafana MUST display the SD and video overhead coefficients in seconds without unit conversion. Grafana MUST display the SD pixel-step coefficient as seconds per 512×512 image-step by multiplying the base metric by `512 * 512`. Grafana MUST display the video unit coefficient as seconds per 832×480 frame-step by multiplying the base metric by `832 * 480`. Relay storage, calculation, and `/metrics` output MUST remain in base units.

Queue ordering MUST read these parameters as specified in [task-pricing.md](./task-pricing.md). Public coefficient queries MUST read these parameters as specified in [task_execution_time.md](./task_execution_time.md). Execution Timeout and estimated completion time calculation MUST read these parameters as specified in [task_timeout.md](./task_timeout.md).
