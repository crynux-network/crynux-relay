# Task Validation and Node Slashing

This document describes the task validation and node slashing implementation in the Crynux Relay codebase.

## Overview

The relay implements a Verifiable Secret Sampling (VSS) consensus protocol to ensure that nodes honestly execute AI tasks. A small percentage of tasks are randomly selected for validation, where the same task is sent to 3 independent nodes and their results are cross-compared. Nodes that submit incorrect results are slashed: their staked tokens are confiscated via a blockchain smart contract call.

The design relies on three cryptographic building blocks:

- **Task ID Commitment**: hides the real task identity until validation time, preventing nodes from knowing whether their task is part of a validation group.
- **VRF (Verifiable Random Function)**: determines, in a publicly verifiable but initially secret way, whether a task will be validated.
- **Perceptual hashing / SHA-256**: provides the similarity metric used to compare results across nodes.

## Task ID Commitment Scheme

When a client creates a task, it does not reveal the real `TaskID`. Instead it provides:

| Field | Description |
|-------|-------------|
| `TaskIDCommitment` | `Keccak256(TaskID \|\| Nonce)` |
| `Nonce` | A random value chosen by the creator |

The real `TaskID` stays hidden until the creator calls the validation endpoint. At that point the relay verifies:

```
Keccak256(TaskID || Nonce) == TaskIDCommitment
```

This ensures that nodes cannot tell whether two concurrent tasks share the same `TaskID` (and therefore belong to the same validation group) until validation is explicitly triggered.

## VRF-Based Task Sampling

### Sampling Seed Generation

When a task is created via the `CreateTask` API, the relay generates a cryptographically random 32-byte `SamplingSeed` and stores it alongside the task. This seed is returned to the client and later used as the VRF input.

### Validation Decision

At validation time, the task creator provides a VRF proof computed over the `SamplingSeed` using their private key. The relay:

1. Parses the creator's public key and verifies that the corresponding Ethereum address matches the task creator.
2. Calls `ecvrf.Secp256k1Sha256Tai.Verify` to validate the VRF proof and obtain the VRF output (`beta`).
3. Determines whether the task is selected for validation:

```
needValidation = (beta mod 100) == 0
```

This gives a **1% sampling rate**: roughly 1 in 100 tasks is selected for cross-validation.

### Single vs Grouped Tasks

| Scenario | Task Count | VRF Result | Validation Type |
|----------|-----------|------------|-----------------|
| Not selected | 1 | `beta mod 100 != 0` | Single task validation |
| Selected | 3 | `beta mod 100 == 0` | Group validation (cross-comparison) |

### LLM Validation Group Hardware

LLM generation is deterministic only within the same GPU variant. A numerical difference produced by another GPU variant can change one generated token, and that token becomes input to the remainder of the generation. Because Relay compares LLM scores by exact string equality, different GPU variants can produce different scores for honest executions and cause an incorrect invalidation.

When an LLM task is selected for group validation, the two additional tasks MUST set `RequiredGPU` and `RequiredGPUVRAM` to the primary task's selected execution GPU name and GPU VRAM. Relay task status MUST return this immutable execution assignment to the creator. Relay MUST match both additional tasks only to nodes with that exact GPU name and GPU VRAM. The creator MUST NOT derive these requirements from the current mutable node record.

### Validation Group Model Files

Every member of a validation group MUST execute with the same exact model files. The creator MUST copy the primary task's TaskArgs and MUST write each primary execution model file's revision into the matching TaskArgs field: LLM `revision`, or SD/video `base_model.revision` / `components.*.revision` matched by repository and format. Relay MUST derive required model file hashes from that pinned TaskArgs and MUST match the additional tasks only to nodes that hold those exact files. Relay task status MUST return the primary task's execution model files to the creator, as specified in [task_batch_api.md](./task_batch_api.md).

Group validation MUST require every started member of the group to have identical `ExecutionModelFileHashes`. Relay MUST reject the validation with an error and MUST NOT change any task, node, account, or event state when the started members differ. A member that was aborted before it started has no execution model files and MUST be excluded from the comparison.

## Task Lifecycle

The full state machine for an inference task:

```
TaskQueued
  → TaskStarted              (node selected, task dispatched)
    → TaskScoreReady          (node submitted result hash)
    → TaskErrorReported       (node reported execution error)
  → TaskEndAborted            (queue or execution timeout)

TaskScoreReady / TaskErrorReported
  → TaskValidated             (single task, VRF confirms no validation needed)
  → TaskGroupValidated        (group task, result matches majority)
  → TaskEndInvalidated        (group task, result does not match majority → SLASH)
  → TaskEndGroupRefund        (group task, result matches but task fee refunded)
  → TaskEndAborted            (group task, no majority found)
  → TaskEndAborted            (creator validation timeout)

TaskValidated / TaskGroupValidated
  → TaskEndSuccess            (single task, result uploaded to client)
  → TaskEndGroupSuccess       (group task, result uploaded to client)
  → TaskEndAborted            (result upload timeout)
```

### Key Timestamps

| Field | Meaning |
|-------|---------|
| `CreateTime` | Task creation time |
| `StartTime` | Node began execution |
| `ScoreReadyTime` | Node submitted the result score/hash |
| `ValidatedTime` | Relay completed validation |
| `ResultUploadedTime` | Result file delivered to client |

## Score Submission

After executing a task, the node submits a **score** (result fingerprint) rather than the full result:

- **SD / SD Fine-tune LoRA tasks**: The score is a perceptual hash (pHash) of the generated image(s). Each pHash is an 8-byte block; multiple images produce concatenated blocks.
- **LLM tasks**: The score is the SHA-256 hash of the full text response.
- **Video tasks**: The score is computed by decoding the encoded `0.mp4` artifact over `K = min(8, num_frames)` uniformly sampled raw `yuv420p` plane-0 luma frames without color-range scaling (`8K` bytes), plus one additional 8-byte audio spectrogram pHash block computed over the per-sample arithmetic channel mean of decoded `float64` PCM when `0.mp4` contains an audio stream (`8(K+1)` bytes). `SubmitScore` MUST reject a video score whose byte length is neither `8K` nor `8(K+1)` or whose bytes are all zero.

The score is submitted via the `SubmitScore` API, which transitions the task to `TaskScoreReady`.

## Validation Logic

The existing validation endpoint MUST continue processing one single task or one three-member VSS group. The batch validation endpoint MUST accept one or more independent validation units in one HTTP request, and every unit MUST retain the validation, locking, fee, QoS, health, and slashing boundary specified in this document. Batch transport and per-unit result behavior are specified in [task_batch_api.md](./task_batch_api.md).

### Single Task Validation (`ValidateSingleTask`)

For tasks where the VRF confirms no validation is needed (single task):

1. Verify the `TaskID` against the stored `TaskIDCommitment`.
2. Verify the VRF proof to confirm the task was correctly classified as non-grouped.
3. If the task status is `TaskScoreReady` → transition to `TaskValidated`.
4. If the task status is `TaskErrorReported` → abort with reason `TaskAbortErrorReported`.

An SD or video task that enters `TaskValidated` MUST provide a calibration sample when its execution GPU snapshot exists. An LLM task MUST wait for verified result upload before it can provide a sample. The complete sample rules are specified in [task_execution_parameters.md](./task_execution_parameters.md).

### Group Task Validation (`ValidateTaskGroup`)

For tasks selected for validation (group of 3 tasks sharing the same real `TaskID`):

1. Verify all 3 `TaskIDCommitment` values against the revealed `TaskID`.
2. Verify the VRF proof to confirm the task was correctly classified as grouped.
3. Sort non-aborted tasks by execution time (fastest first) and assign QoS scores: 1st = 10, 2nd = 5, 3rd = 2. Tasks already in `TaskEndAborted` receive 0.
4. Compare results pairwise to determine the majority.

Before these operations, Relay MUST load all three group tasks. If any member has reached `TaskEndAborted` with `TaskAbortCreatorValidationTimeout`, Relay MUST permanently reject validation of the entire group. This check MUST occur before writing `TaskID`, assigning validation ranks, comparing scores, changing statuses, processing fees, updating QoS, or processing slash effects. Relay MUST NOT exclude the expired task and continue with the other members.

Each remaining `TaskScoreReady` or `TaskErrorReported` member MUST keep its own creator-validation deadline and MUST expire independently if validation is not completed.

### Result Comparison

The comparison method depends on task type:

| Task Type | Method | Match Condition |
|-----------|--------|-----------------|
| SD / SD Fine-tune LoRA | Hamming distance on pHash blocks | Distance < `DistanceThreshold` for every 8-byte block |
| LLM | Exact string comparison | Score strings are identical |
| Video | Two-level Hamming distance on sampled frame pHash blocks (+ optional audio block) | Equal score length (`8K` or `8(K+1)` bytes), mean visual Hamming distance < `VideoDistanceMeanThreshold`, maximum visual block Hamming distance < `VideoDistanceMaxThreshold`, and audio block Hamming distance < `VideoAudioDistanceThreshold` when present |

The `DistanceThreshold` is configured via `task.validation.distance_threshold` in the application config. Video validation thresholds MUST be configured via `task.validation.video_distance_mean_threshold`, `task.validation.video_distance_max_threshold`, `task.validation.video_audio_distance_threshold`, and `task.validation.video_upload_audio_distance_threshold`. During `UploadResult` for a video task, Relay MUST verify that the uploaded `0.mp4` contains a valid `h264` (`yuv420p`) video stream with positive dimensions, exact frame count equal to `task_config.num_frames` (default `81`), and exact `width` and `height` whenever `width` or `height` is explicitly set in `task_config`. When `width` or `height` is omitted in `task_config`, Relay MUST NOT compare the uploaded video dimensions against the pricing fallback dimensions (`832x480` or raw conditioning image size), because omitting `width` or `height` delegates spatial sizing to each video model's native default resolution or spatial-grid alignment of conditioning images, whereas the fallback dimensions in Relay pricing are solely a workload estimation baseline and do not represent the encoded output resolution. Relay MUST recompute the score on CPU from the uploaded `0.mp4`, require exact equality across the `K` visual blocks, and require Hamming distance <= `task.validation.video_upload_audio_distance_threshold` on the audio block when present. Content or score mismatches on the uploaded file MUST be rejected as a file validation error, whereas missing `ffprobe`/`ffmpeg` binaries, subprocess timeouts, or OS execution errors MUST be logged and returned as internal server errors without blaming the node's upload.

### Group Validation Outcomes

Given 3 finished tasks (A, B, C), the relay compares all pairs and assigns terminal states:

| Matching Pattern | A | B | C |
|-----------------|---|---|---|
| All 3 match (A=B, A=C, B=C) | `GroupValidated` | `GroupRefund` | `GroupRefund` |
| A=B only (C differs) | `GroupValidated` | `GroupRefund` | **`EndInvalidated`** |
| A=C only (B differs) | `GroupValidated` | **`EndInvalidated`** | `GroupRefund` |
| B=C only (A differs) | **`EndInvalidated`** | `GroupValidated` | `GroupRefund` |
| None match | `EndAborted` | `EndAborted` | `EndAborted` |
| All 3 aborted before scoring | QoS scores set to NULL, no long-term QoS update | | |

When only 2 of 3 tasks finished (the third was aborted before scoring):
- If the 2 finished tasks match → first gets `GroupValidated`, second gets `GroupRefund`
- If they do not match → both get `EndAborted` with reason `TaskAbortIncorrectResult`

When fewer than 2 tasks finished, no comparison is possible. A single finished task MUST be aborted with reason `TaskAbortGroupTimeout`; its result is not judged incorrect and the task fee is refunded to the creator.

Long-term QoS scoring for tasks already in `TaskEndAborted` follows these rules:
- If the group contains at least one non-aborted task, each assigned task aborted due to `TaskAbortExecutionTimeout` or `TaskAbortTimeout` MUST contribute a Task QoS score of `0` to its selected node's long-term QoS rolling average.
- If all 3 tasks in the group are already aborted, all 3 Task QoS scores MUST be treated as NULL and MUST NOT update any node's long-term QoS rolling average.

A task reaching `EndInvalidated` enters the configured slash path for its assigned node. Passive slash mode records pending review evidence, and active mode triggers the node slash through `SlashNode`. The passive slash flow, evidence model, pending review states, and admin approval path are specified in `passive_slash_model.md`.

### Payment Distribution in Groups

When a validation group completes, the task fee is distributed among validated nodes proportionally to their QoS scores:

```
payment_i = task_fee_i * qos_score_i / total_qos_score
```

Where `total_qos_score` is the sum of QoS scores across all valid tasks in the group. Remainder from integer division is added to the last valid task's payment.

Tasks in `GroupRefund` status have their task fee refunded to the creator since the task was a duplicate used purely for validation.

SD and video tasks entering `TaskGroupValidated` or `TaskEndGroupRefund` MUST provide validation-confirmed calibration samples when their execution GPU snapshots exist. LLM group samples MUST wait for a verified successful group result upload. A same-score `TaskEndGroupRefund` task MUST reuse only the verified completion-token count and MUST use its own workload, execution duration, and GPU snapshot. These execution parameter rules MUST NOT alter result comparison, payment, or slashing.

## Node Slashing

### When Slashing Occurs

A node is slash-eligible when its submitted result does not match the majority in a validation group. Specifically, the task transitions to `TaskEndInvalidated`. When `task.validation.passive_slash_mode` is `false`, Relay calls `SlashNode` with the offending task ID commitment. When `task.validation.passive_slash_mode` is `true`, Relay creates a pending slash review record and does not execute the slash during validation.

The authenticated admin API `POST /v2/admin/nodes/slash` also calls `SlashNode`. Admin-triggered slash uses the node row's current network and does not have an offending task ID commitment, so the emitted `NodeSlashed` Relay event MUST use `0x` as the task ID commitment placeholder.

### Slash Execution Flow

1. **Node status** is set to `NodeStatusQuit`.
2. **All cached models** associated with the node are deleted from the database.
3. Active vesting records for the node address are marked with `slashed = true` across all vesting types.
4. A **`NodeStaking::slashStaking`** blockchain transaction is queued when the node has active operator staking on its current blockchain network. This calls the `slashStaking` method on the `NodeStaking` smart contract and confiscates only the operator stake.
5. Two Relay events are emitted in order: `NodeQuit` with the blockchain transaction ID, then `NodeSlashed` with the offending task ID commitment or the admin slash placeholder.
6. After the `NodeStaking.NodeSlashed` chain event is confirmed, Relay MUST mark active vesting records for the node address as slashed across all vesting types as an idempotent backstop and MUST create or resume the delegated slash job for that confirmed chain event.
7. The delegated slash job MUST queue bounded `DelegatedStaking::slashNodeDelegations` transactions. Each transaction MUST include no more than `blockchains.<network>.delegated_staking_slash_batch_size` delegator addresses.
8. Relay MUST process confirmed `DelegatedStaking.DelegatorSlashed` events as the source of truth for delegated slash progress. Relay MUST write one audit row per slashed delegator, mark only confirmed non-slashed delegation rows `slashed = true`, remove them from active delegation caches, and emit one generic `DelegatedStakingSlashed` Relay event per confirmed slashed delegator.
9. Relay MUST complete the delegated slash job only when the `DelegatedStaking` contract reports zero remaining delegations for the node.

Each confirmed `NodeStaking.NodeSlashed` chain event MUST have a distinct delegated slash job. Reprocessing the same chain event MUST resume the existing job for that event. A later slash of the same node address after a completed delegated slash job MUST create a new delegated slash job.

The node address MUST NOT join another blockchain network while any delegated slash job for that node address is not completed.

### Normal Quit, Recovery Quit, and Slashed Quit

| Scenario | Node-owner chain action | Relay smart contract call | Token outcome |
|----------|-------------------------|---------------------------|---------------|
| Normal node quit | `NodeStaking::tryUnstake` before Relay quit API | `NodeStaking::unstake` | Tokens returned to node |
| On-chain recovery quit | `NodeStaking::tryUnstake`, then `NodeStaking::forceUnstake` if Relay does not complete unstake | `NodeStaking::unstake` when Relay is available | Tokens returned to node |
| Slashed quit | None required | `NodeStaking::slashStaking` | Tokens confiscated |

Local quit completion is handled by `SetNodeStatusQuit`, differentiated by the `slashed` boolean parameter. The complete node quit, Relay admin unstake, on-chain recovery, and kickout flow is specified in `node_quit_and_unstake.md`.

## Task Timeout and Abort

Tasks can be aborted for several reasons:

| Abort Reason | Description |
|-------------|-------------|
| `TaskAbortQueueTimeout` (12) | An ordinary task reached its queue deadline before node assignment. |
| `TaskAbortExecutionTimeout` (13) | An assigned Node did not submit a score or report a task error by the execution deadline. |
| `TaskAbortTimeout` (1) | SDFT timeout or a legacy timeout record. |
| `TaskAbortCreatorCancelled` | The creator cancelled a task while it was still `TaskQueued`. |
| `TaskAbortCreatorValidationTimeout` | The creator did not complete validation while the task was `TaskScoreReady` or `TaskErrorReported`. |
| `TaskAbortResultUploadTimeout` | The selected node did not upload the validated result before the result-upload deadline. |
| `TaskAbortModelDownloadFailed` | Model download failed on the node |
| `TaskAbortIncorrectResult` | Result failed validation: the group comparison ran and no majority was found |
| `TaskAbortTaskFeeTooLow` | Task fee was too low to attract eligible nodes |
| `TaskAbortGroupTimeout` | The task finished but fewer than 2 tasks in its validation group finished, so the result could not be validated |
| `TaskAbortErrorReported` | A single (non-grouped) task ended in `TaskErrorReported` during validation |

The public `POST /v1/inference_tasks/:task_id_commitment/abort_reason` API MUST accept only `TaskAbortCreatorCancelled`, only from the creator, and only while the task is `TaskQueued`. It MUST reject all other reasons and every task in `TaskStarted` or a later status. Relay-internal protocol and deadline aborts MUST NOT use this API.

`TaskAbortCreatorValidationTimeout` MUST keep the task aborted and MUST distribute its fee by the successful-task split because the creator failed to complete the protocol while the node remained occupied. The payment compensates node occupancy and MUST NOT indicate that Relay verified the score or error report as correct. This rule MUST apply to both `TaskScoreReady` and `TaskErrorReported`. Relay MUST NOT assign validation rank, update group `Q_long`, apply a node penalty, apply a result-upload success boost, or slash a node for this timeout.

Every other aborted reason MUST refund the task fee. A node execution timeout (`TaskAbortExecutionTimeout` or execution-stage `TaskAbortTimeout`) and `TaskAbortResultUploadTimeout` MUST apply the corresponding node health penalty and health exclusion rule. Short-term health MUST NOT permanently kick out a node. Permanent QoS kickout MUST depend only on the long-term QoS condition after the required sample count. Queue timeout and creator cancellation MUST NOT penalize a node. Complete deadline, fee, Node Busy, and finish behavior is specified in [task_timeout.md](./task_timeout.md).

## Error Reporting in Validation

Protocol task-error reporting is specified in [task_error_reporting.md](./task_error_reporting.md).

During group validation, a member in `TaskErrorReported` is a submitted result, not a skipped member. If one Node reports an error while the other two submit matching scores, the error-reporting Node is treated as having submitted an incorrect result and is invalidated (slashed).

## Configuration

| Config Key | Description |
|-----------|-------------|
| `task.validation.distance_threshold` | Maximum Hamming distance per 8-byte pHash block for SD and SD Fine-tune LoRA result comparison |
| `task.validation.video_distance_mean_threshold` | Strict upper bound on mean visual pHash Hamming distance across sampled video frames |
| `task.validation.video_distance_max_threshold` | Strict upper bound on single-frame visual pHash Hamming distance for video comparison |
| `task.validation.video_audio_distance_threshold` | Strict upper bound on audio spectrogram pHash Hamming distance for video group comparison |
| `task.validation.video_upload_audio_distance_threshold` | Inclusive upper bound on audio spectrogram pHash Hamming distance during `UploadResult` CPU verification |
| `task.validation.passive_slash_mode` | Required boolean that controls whether validation invalidation records pending slash evidence or executes automatic slash |
| `qos.score_pool_size` | Number of task scores in the rolling QoS pool (default: 50) |
| `qos.kickout_threshold` | QoS score below which a node is permanently kicked out |
| `qos.health_exclude_enter_threshold` | Strict short-term health threshold below which a node-attributed timeout enters health exclusion |
| `qos.health_exclude_exit_threshold` | Short-term health threshold at or above which an excluded node can start a task and clear exclusion |

## Relevant Source Files

| File | Description |
|------|-------------|
| `service/validate_task.go` | Core validation logic: VRF verification, task ID commitment check, group result comparison |
| `service/task_status.go` | Task state transitions, slash trigger (`SetTaskStatusEndInvalidated`), abort handling |
| `service/node.go` | Node lifecycle: `SlashNode`, `nodeFinishTask`, `SetNodeStatusQuit` |
| `service/slash_evidence.go` | Passive slash evidence snapshots, input/output evidence file tracking, and pending slash evidence updates |
| `service/qos.go` | QoS scoring, health penalty/boost, permanent kickout check |
| `service/start_task.go` | Task queue processing and node dispatch |
| `service/select_nodes.go` | Node selection for task assignment (weighted by QoS and staking) |
| `blockchain/nodeStaking.go` | Blockchain interactions: `SlashStaking`, `QueueSlashStaking`, `Unstake`, `QueueUnstake` |
| `docs/node_quit_and_unstake.md` | Node quit, Relay admin unstake, on-chain recovery unstake, kickout, and slash precedence |
| `blockchain/task.go` | Perceptual hash and SHA-256 hash computation for SD and LLM result scoring |
| `blockchain/video_hash.go` | MP4 container verification and CPU multi-frame luma/audio VSS hash computation for video results |
| `models/inference_task.go` | Task model, status enum, abort reason enum |
| `models/node.go` | Node model with staking, health, and QoS fields |
| `models/event.go` | Event types: `NodeSlashed`, `NodeKickedOut`, `TaskEndInvalidated`, etc. |
| `models/slash_evidence.go` | Pending slash and slash evidence models |
| `utils/vrf.go` | VRF validation sampling decision (`VrfNeedValidation`) |
| `utils/hamming.go` | Hamming distance calculation for pHash comparison |
| `utils/commitment.go` | Task ID commitment utility |
| `api/v1/inference_tasks/validate_task.go` | Validation API endpoint |
| `api/v1/inference_tasks/submit_score.go` | Score submission API endpoint |
| `api/v1/inference_tasks/report_task_error.go` | Error reporting API endpoint |
| `api/v1/inference_tasks/create_task.go` | Task creation API endpoint |
| `config/app_config.go` | Configuration struct with task and QoS settings |
