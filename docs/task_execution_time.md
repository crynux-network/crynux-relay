# Task Execution Time Coefficients API

This document specifies the public Relay APIs that return SD, video, and LLM execution-time coefficients. Coefficient production and selection are specified in [task_execution_parameters.md](./task_execution_parameters.md). These APIs MUST return the selected base coefficients; they MUST NOT receive workload values, MUST NOT return a combined `estimated_seconds`, and MUST NOT apply `timeout_multiplier`.

SDFT LoRA MUST NOT have an execution-time coefficient API.

## Endpoints

Relay MUST expose:

```text
GET /v2/models/sd/execution-time
GET /v2/models/llm/execution-time
GET /v2/models/video/execution-time
```

All three endpoints MUST be public and MUST NOT require authentication.

A request that names a model absent from `loaded_models` MUST still return coefficients. Relay MUST use matching calibration records only after `RequiredModelFilesHash` is resolved as specified in [Model Files Resolution and Parameter Selection](#model-files-resolution-and-parameter-selection), and MUST use configured initial parameters when `RequiredModelFilesHash` cannot be resolved or no matching ready record exists. These endpoints MUST NOT return 404.

## Query Parameters

All three endpoints MUST accept:

| Parameter | Required | Rules |
|-----------|----------|-------|
| `model` | yes | Non-empty. Relay MUST apply `NormalizeModelName`. |
| `revision` | no | Optional 40-character hexadecimal commit SHA for the base `model`, normalized to lowercase. A non-empty value that is not a 40-character hexadecimal commit SHA MUST return 400. |
| `dtype` | yes | Relay MUST accept `float16`, `bfloat16`, and `float32` case-insensitively and MUST match calibration records against the lowercased value. Missing, empty, `auto`, and any other value MUST return 400. |
| `quantization_config` | no | The complete `quantization_config` as one JSON value. Relay MUST compute `QuantizationConfigHash` as the SHA-256 of its canonical JSON. When absent or empty, Relay MUST hash the canonical JSON `null`. A value that is not valid JSON MUST return 400. |
| `min_vram` | exclusive | Positive integer GB. |
| `gpu_name` | exclusive with `gpu_vram` | Non-empty GPU name. |
| `gpu_vram` | exclusive with `gpu_name` | Positive integer GB. |

`GET /v2/models/sd/execution-time` and `GET /v2/models/video/execution-time` MUST also accept:

| Parameter | Required | Rules |
|-----------|----------|-------|
| `components` | no | Optional JSON object matching TaskArgs `components`. Each entry MUST have a non-empty component key, non-empty `format`, and non-empty `repo` (normalized with `NormalizeModelName`), plus optional 40-character hexadecimal `revision` (normalized to lowercase) and optional `format_kwargs` object. Invalid JSON, a non-object JSON value, missing `format` or `repo`, or an invalid component `revision` MUST return 400. |

A request MUST use exactly one selection mode:

1. `min_vram` without `gpu_name` and without `gpu_vram`.
2. `gpu_name` and `gpu_vram` together, without `min_vram`.

Relay MUST return 400 when:

- `model` is missing or empty.
- `revision` is non-empty and not a 40-character hexadecimal commit SHA.
- `components` (on `sd` or `video`) is non-empty and not a valid component map, omits `format` or `repo`, or contains a non-empty `revision` that is not a 40-character hexadecimal commit SHA.
- `dtype` is missing, empty, or not one of `float16`, `bfloat16`, or `float32` (case-insensitive).
- both modes are present.
- neither mode is present.
- only `gpu_name` or only `gpu_vram` is present.
- `min_vram` is `0`.
- `gpu_vram` is `0`.
- `gpu_name` is empty after whitespace normalization.
- `quantization_config` is not valid JSON.

`gpu_name` MUST match stored calibration `GPUName` values, including letter case. Relay MUST apply the same whitespace normalization used for node-reported GPU names. After that normalization, the name MUST be compared exactly.

## Model Files Resolution and Parameter Selection

Relay MUST construct the required `ModelFileEntry` list from the base `model` (with `format = "diffusers"` for `sd` and `video`, and empty `format` for `llm`) plus any `components` entries, excluding LoRA. Relay MUST resolve `RequiredModelFilesHash` locally and MUST NOT make external HuggingFace HTTP requests:

1. An entry with a `revision` MUST use that exact commit.
2. For each entry whose `revision` is omitted, Relay MUST select a commit revision held by online (`Available` or `Busy`) nodes using the deterministic `SelectNetworkModelFileRevision` rule.
3. When every entry resolves through steps 1 and 2, Relay MUST compute `RequiredModelFilesHash` from those exact model file hashes.
4. When one or more entries without a `revision` are not held by any online node, Relay MUST return the configured `initial` coefficients. Relay MUST NOT select a revision from the `model_files` catalog or from calibration records.

This deterministic rule MUST remain in use for public estimates when task creation uses weighted revision sampling. For a request that omits any revision, the returned coefficients are a reference estimate. Task creation may select a different set of commits, and queue priority and execution timeout use the model files pinned to the actual task.

With the resolved `(TaskType, ModelName, DType, RequiredModelFilesHash, QuantizationConfigHash)`, Relay MUST select coefficients from the in-memory execution-parameter cache using the unified readiness and hardware selection rules specified in [task_execution_parameters.md](./task_execution_parameters.md):

- `min_vram` mode MUST use the minimum-VRAM selection rule (`min_vram`) and share the aggregate cache keyed by `(TaskType, VRAMDemand, ModelName, DType, RequiredModelFilesHash, QuantizationConfigHash)` with task creation.
- `gpu_name` and `gpu_vram` mode MUST use the specific-GPU selection rule (`(gpu_name, gpu_vram)`).

## Response

The response body MUST use the standard Relay v2 response envelope.

SD:

```json
{
  "message": "success",
  "data": {
    "overhead_seconds": 30,
    "seconds_per_sd_pixel_step": 0.00003814697265625
  }
}
```

`overhead_seconds` and `seconds_per_sd_pixel_step` MUST come from the selected calibration records, or from the configured initial SD overhead and initial SD rate when no record is selected.

Video:

```json
{
  "message": "success",
  "data": {
    "overhead_seconds": 30,
    "seconds_per_video_unit": 0.000001
  }
}
```

`overhead_seconds` and `seconds_per_video_unit` MUST come from the selected video calibration records, or from `task.pricing.calibration.initial_video_overhead_seconds` and `task.pricing.calibration.initial_seconds_per_video_unit` when no record is selected.

LLM:

```json
{
  "message": "success",
  "data": {
    "constant_seconds": 30,
    "seconds_per_input_token": 0.0004,
    "seconds_per_output_token": 0.1,
    "model_switch_seconds": 120,
    "seconds_per_image": 10,
    "seconds_per_megapixel": 5
  }
}
```

`constant_seconds`, `seconds_per_output_token`, `model_switch_seconds`, `seconds_per_image`, and `seconds_per_megapixel` MUST use the same units as the in-memory calibration coefficients.

The in-memory cache MUST continue to store LLM text-input cost as `seconds_per_input_byte`. The public LLM response MUST set:

```
seconds_per_input_token = seconds_per_input_byte * 4
```

The factor `4` MUST be a code constant. It MUST NOT be a configuration value. The public response MUST NOT include `seconds_per_input_byte`.

## Downstream Duration

Callers MUST compute duration from the returned coefficients and their own workload.

SD:

```
estimated_seconds =
    overhead_seconds
    + num_images * image_width * image_height * steps * seconds_per_sd_pixel_step
```

Video:

```
estimated_seconds =
    overhead_seconds
    + resolved_width * resolved_height * num_frames * steps * seconds_per_video_unit
```

LLM:

```
estimated_seconds =
    constant_seconds
    + seconds_per_input_token * input_tokens
    + seconds_per_output_token * output_tokens
    + model_switch_seconds * model_switched
    + seconds_per_image * image_count
    + seconds_per_megapixel * (image_pixels / 1000000)
```

`model_switched` MUST be `1` when the selected node must switch models and `0` otherwise. These APIs MUST NOT accept `input_tokens`, `output_tokens`, `num_images`, `num_frames`, width, height, or `steps`.
