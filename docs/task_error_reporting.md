# Task Error Reporting

This document specifies the Relay protocol for deterministic task-argument failures reported by Nodes, and how that path differs from execution timeout.

Node-side classification of `TaskInvalid` versus `TaskExecutionError` is specified in the Node `task_error_reporting.md` document. Diagnostic traceback storage is specified in [task_error_diagnostic.md](./task_error_diagnostic.md). Validation-group comparison rules for `TaskErrorReported` members are specified in [task_validation_and_slashing.md](./task_validation_and_slashing.md). Fee ledger effects are specified in [task_fee_charge_and_settlement.md](./task_fee_charge_and_settlement.md). Execution-stage deadlines are specified in [task_timeout.md](./task_timeout.md).

## Two Protocol Failure Paths

Relay recognizes exactly two protocol outcomes for a selected Node that does not complete a successful score submission:

| Path | Node action | Relay status progress | Typical terminal abort reason |
|------|-------------|----------------------|-------------------------------|
| Deterministic task error | MUST call `ReportTaskError` | `TaskStarted` → `TaskErrorReported` → creator validation | `TaskAbortErrorReported` for a validated single task. VSS outcomes depend on the group. |
| Responsibility-unknown execution failure | MUST NOT call `ReportTaskError` | Task remains `TaskStarted` / `TaskParametersUploaded` until the execution deadline | `TaskAbortExecutionTimeout` for ordinary tasks, `TaskAbortTimeout` for SDFT |

A deterministic task error is a failure that every honest Node MUST reproduce for the same TaskArgs (for example, unsupported task arguments for the selected model). A responsibility-unknown failure is any other local failure where Relay cannot assume every Node would fail the same way (for example, download failure, out-of-memory, or an unclassified exception).

Relay MUST NOT treat diagnostic `POST /v2/tasks/:task_id_commitment/node_error` as a protocol error report. Diagnostics MUST NOT change Task status or settlement.

## ReportTaskError API and State

The selected Node MUST report a deterministic task-argument error through `POST /v1/inference_tasks/:task_id_commitment/task_error` while the task is in `TaskStarted`. The Node signs the report, including its classification in `task_error`.

A successful protocol report MUST:

1. Store the Node's submitted `task_error` on the task.
2. Transition the task to `TaskErrorReported`.
3. Start the creator-validation deadline for that task, as specified for `TaskErrorReported` in [task_timeout.md](./task_timeout.md).

`TaskErrorReported` is a submitted protocol result, symmetric with `TaskScoreReady`. Creator validation MUST still run. Entering `TaskErrorReported` MUST NOT skip single-task validation or VSS group validation. Group comparison, invalidation, and slash rules for members in `TaskErrorReported` are specified in [task_validation_and_slashing.md](./task_validation_and_slashing.md).

For a single task that is not selected for group validation, successful creator validation of `TaskErrorReported` MUST abort the task with reason `TaskAbortErrorReported`.

### Interpreting task status responses

Single-task and batch status responses MUST preserve the Node's original report after validation or expiration. Clients MUST interpret the fields independently.

| Field | Meaning |
|-------|---------|
| `status` | Relay's current task state. `TaskErrorReported` means the Node submitted an error and creator validation is pending. |
| `abort_reason` | Relay's reason for ending a task in `TaskEndAborted`. Clients MUST use this field to identify why an aborted task ended. |
| `task_error` | The selected Node's classification. `0` (`TaskErrorNone`) means no protocol error was reported. `1` (`TaskErrorParametersValidationFailed`) means the Node reported invalid task arguments. |
| `error_message` | The Node's creator-visible explanation of its report, when supplied. |

Clients MUST NOT infer the task's final outcome or the validity of the Node's claim from `task_error`. VSS compares error reports by `TaskErrorReported` status without comparing their numeric classifications or messages.

For example, suppose a Node reports `task_error = 1` for an ordinary inference task. If group validation finds matching scores from the other two Nodes, the reporting member reaches `TaskEndInvalidated`. If the creator instead misses the validation deadline, the member reaches `TaskEndAborted` with `TaskAbortCreatorValidationTimeout`. Both outcomes retain `task_error = 1`.

## Protocol `error_message`

The Node MUST supply a concrete, human-readable `error_message` that describes the deterministic TaskArgs failure (for example, that the selected model does not support `negative_prompt`). The message MUST be the Node-facing failure explanation for that `TaskInvalid` outcome. It MUST NOT be the full Worker traceback.

Relay MUST:

- accept legacy signed reports that omit `error_message` and return an empty string for those reports;
- persist `error_message` on the task record with the protocol error report;
- return `error_message` on creator-visible task status responses, including batch status;
- keep `error_message` readable after the task reaches `TaskEndAborted` with `TaskAbortErrorReported`.

Upper-layer services that expose task failure to end users (Bridge, Crynux AS, and equivalent creators) MUST forward Relay's protocol `error_message` to the caller. They MUST NOT replace it with only a generic abort-reason label when the protocol message is present.

Protocol `error_message` MUST NOT depend on [task_error_diagnostic.md](./task_error_diagnostic.md). Diagnostic storage MAY retain a separate message and full stack trace for operators.

## Fee and Health Contrast

When a task ends with `TaskAbortErrorReported`, Relay MUST refund the full task fee and MUST NOT create task income for the selected Node. The refund reason is that this path rejects the task for a deterministic argument error and does not produce a successful paid GPU execution result. The Node is not paid for detecting an invalid task. Ledger rules are specified in [task_fee_charge_and_settlement.md](./task_fee_charge_and_settlement.md).

When a Node submits neither a score nor a task error by the execution deadline (`TaskAbortExecutionTimeout` for ordinary tasks, `TaskAbortTimeout` for SDFT), Relay MUST also refund the full task fee, and MUST apply the execution-timeout Node health penalty specified in [task_timeout.md](./task_timeout.md).

`TaskAbortCreatorValidationTimeout` on `TaskErrorReported` keeps the existing successful-task fee split compensation rule in [task_timeout.md](./task_timeout.md) and [task_fee_charge_and_settlement.md](./task_fee_charge_and_settlement.md). That payment compensates occupied Node time after the creator failed to complete validation. It MUST NOT mean Relay verified the error report as correct.

## Relevant Source Files

| File | Description |
|------|-------------|
| `api/v1/inference_tasks/report_task_error.go` | Protocol `ReportTaskError` API |
| `service/task_status.go` | `SetTaskStatusErrorReported` and abort settlement |
| `service/validate_task.go` | Single-task and group validation, including `TaskErrorReported` members |
