# Task Error Reporting

This document specifies the Relay protocol for deterministic task-argument failures reported by Nodes, and how that path differs from execution timeout.

Node-side classification of `TaskInvalid` versus `TaskExecutionError` is specified in the Node `task_error_reporting.md` document. Diagnostic traceback storage is specified in [task_error_diagnostic.md](./task_error_diagnostic.md). Validation-group comparison rules for `TaskErrorReported` members are specified in [task_validation_and_slashing.md](./task_validation_and_slashing.md). Fee ledger effects are specified in [task_fee_charge_and_settlement.md](./task_fee_charge_and_settlement.md). Execution-stage deadlines are specified in [task_timeout.md](./task_timeout.md).

## Two Protocol Failure Paths

Relay recognizes exactly two protocol outcomes for a selected Node that does not complete a successful score submission:

| Path | Node action | Relay status progress | Typical terminal abort reason |
|------|-------------|----------------------|-------------------------------|
| Deterministic task error | MUST call `ReportTaskError` | `TaskStarted` / `TaskParametersUploaded` → `TaskErrorReported` → creator validation → often `TaskEndAborted` with `TaskAbortErrorReported` | `TaskAbortErrorReported` |
| Responsibility-unknown execution failure | MUST NOT call `ReportTaskError` | Task remains `TaskStarted` / `TaskParametersUploaded` until the execution deadline | `TaskAbortTimeout` |

A deterministic task error is a failure that every honest Node MUST reproduce for the same TaskArgs (for example, unsupported task arguments for the selected model). A responsibility-unknown failure is any other local failure where Relay cannot assume every Node would fail the same way (for example, download failure, out-of-memory, or an unclassified exception).

Relay MUST NOT treat diagnostic `POST /v2/tasks/:task_id_commitment/node_error` as a protocol error report. Diagnostics MUST NOT change Task status or settlement.

## ReportTaskError API and State

The selected Node MUST report a deterministic task error through the existing `ReportTaskError` API while the task is in `TaskStarted` or an equivalent pre-score status accepted by that API.

A successful protocol report MUST:

1. Store the task error classification enum on the task (today: `TaskErrorParametersValidationFailed`).
2. Transition the task to `TaskErrorReported`.
3. Start the creator-validation deadline for that task, as specified for `TaskErrorReported` in [task_timeout.md](./task_timeout.md).

`TaskErrorReported` is a submitted protocol result, symmetric with `TaskScoreReady`. Creator validation MUST still run. Entering `TaskErrorReported` MUST NOT skip single-task validation or VSS group validation. Group comparison, invalidation, and slash rules for members in `TaskErrorReported` are specified in [task_validation_and_slashing.md](./task_validation_and_slashing.md).

For a single task that is not selected for group validation, successful creator validation of `TaskErrorReported` MUST abort the task with reason `TaskAbortErrorReported`.

## Protocol `error_message`

The protocol error report MUST carry a concrete, human-readable `error_message` that describes the deterministic TaskArgs failure (for example, that the selected model does not support `negative_prompt`). The message MUST be the Node-facing failure explanation for that `TaskInvalid` outcome. It MUST NOT be the full Worker traceback.

Relay MUST:

- require `error_message` on `ReportTaskError`;
- persist `error_message` on the task record with the protocol error report;
- return `error_message` on creator-visible task status responses, including batch status;
- keep `error_message` readable after the task reaches `TaskEndAborted` with `TaskAbortErrorReported`.

The task error enum classifies the failure for protocol machinery. `error_message` is the creator-visible explanation. The enum MUST NOT replace `error_message`.

Upper-layer services that expose task failure to end users (Bridge, Crynux AS, and equivalent creators) MUST forward Relay's protocol `error_message` to the caller. They MUST NOT replace it with only a generic abort-reason label when the protocol message is present.

Protocol `error_message` MUST NOT depend on [task_error_diagnostic.md](./task_error_diagnostic.md). Diagnostic storage MAY retain a separate message and full stack trace for operators.

## Fee and Health Contrast

When a task ends with `TaskAbortErrorReported`, Relay MUST refund the full task fee and MUST NOT create task income for the selected Node. The refund reason is that this path rejects the task for a deterministic argument error and does not produce a successful paid GPU execution result. The Node is not paid for detecting an invalid task. Ledger rules are specified in [task_fee_charge_and_settlement.md](./task_fee_charge_and_settlement.md).

When a task ends with execution-stage `TaskAbortTimeout` after the Node stayed silent, Relay MUST also refund the full task fee, and MUST apply the execution-timeout Node health penalty specified in [task_timeout.md](./task_timeout.md).

`TaskAbortCreatorValidationTimeout` on `TaskErrorReported` keeps the existing successful-task fee split compensation rule in [task_timeout.md](./task_timeout.md) and [task_fee_charge_and_settlement.md](./task_fee_charge_and_settlement.md). That payment compensates occupied Node time after the creator failed to complete validation. It MUST NOT mean Relay verified the error report as correct.

## Relevant Source Files

| File | Description |
|------|-------------|
| `api/v1/inference_tasks/report_task_error.go` | Protocol `ReportTaskError` API |
| `service/task_status.go` | `SetTaskStatusErrorReported` and abort settlement |
| `service/validate_task.go` | Single-task and group validation, including `TaskErrorReported` members |
