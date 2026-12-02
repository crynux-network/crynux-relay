## Documentation Index

| Document | Description |
|----------|-------------|
| [architecture.md](./architecture.md) | Single Relay service boundary, configured blockchain networks, node current blockchain network, and terminology rules |
| [task_execution_parameters.md](./task_execution_parameters.md) | SD, video, and LLM workload fields, exact GPU execution parameter calibration, cold start, persistence, and base-unit metrics |
| [task_execution_time.md](./task_execution_time.md) | Public SD, video, and LLM execution-time coefficient APIs, optional revision and component resolution, min_vram and specific-GPU selection, and token-unit conversion |
| [task-pricing.md](./task-pricing.md) | Queue execution-time estimate, VRAM weighting, immutable task priority, parameter aggregation, dispatch ordering, and the public queued-task priority snapshot API |
| [task_matching.md](./task_matching.md) | Node scheduling index, batch matching rounds, model file readiness handling, execution model file resolution, in-round reservation, and dispatch consistency |
| [node_selection.md](./node_selection.md) | Qualification filters, model file gate, staking and QoS weight, in-memory locality, and weighted sampling |
| [task_batch_api.md](./task_batch_api.md) | Creator-facing batch creation, required model file handling, status, validation, cancellation, and whole-task result-download contracts |
| [qos.md](./qos.md) | Long-term performance score (`Q_long`) and short-term reliability factor (`H`) that compose the runtime QoS |
| [task_version.md](./task_version.md) | Version matching rules between task requirements and node capabilities |
| [node_quit_and_unstake.md](./node_quit_and_unstake.md) | Node quit, Relay admin unstake, on-chain recovery unstake, kickout, and slash precedence |
| [task_timeout.md](./task_timeout.md) | Queue, execution, creator-validation, and result-upload deadlines with abort, fee, Node Busy, health, and API behavior |
| [queue_timeout.md](./queue_timeout.md) | Creator-supplied queue wait budget for flexible pricing, default and max configuration, create contract, and resolved deadline |
| [task_validation_and_slashing.md](./task_validation_and_slashing.md) | VSS validation lifecycle, result comparison, and slashing conditions |
| [deterministic_execution.md](./deterministic_execution.md) | Operational determinism, rare LLM result divergence, token-decision boundaries, and execution-mode validation requirements |
| [task_tracing.md](./task_tracing.md) | Admin task trace target, lifecycle timestamps, model-ready candidate snapshots, validation, upload, and missing-data reporting |
| [task_error_reporting.md](./task_error_reporting.md) | Protocol task-error reporting versus execution timeout |
| [task_error_diagnostic.md](./task_error_diagnostic.md) | Node task diagnostic storage and Admin query |
| [task_history_retention.md](./task_history_retention.md) | Configurable retention cleanup for terminal inference tasks, node task errors, task artifacts, and the `events` stream |
| [passive_slash_model.md](./passive_slash_model.md) | Passive slash review mode, slash evidence capture, pending slash states, and admin approval flow |
| [relay_event_stream.md](./relay_event_stream.md) | Relay `events` table, v1 event APIs, node watcher polling, and single-shot model file download events |
| [model_distribution.md](./model_distribution.md) | Demand-driven model file set distribution controller, required models by VRAM, persisted download selections, timeout and replacement, and on-disk authority |
| [model_whitelist.md](./model_whitelist.md) | Configurable normalized model-name allowlist for task creation, matching abort, node inventory reports, and loaded models |
| [quantization_platform_support.md](./quantization_platform_support.md) | Linux-CUDA-only quantization detection, `RequireLinuxCuda`, platform suffix filtering for matching and model distribution, and the supported-load matrix |
| [loaded_models.md](./loaded_models.md) | Successful model execution projection keyed by exact model files and cache hash with concrete dtype, authoritative node model reports, node counts, and public v2 loaded models API |
| [all_nodes_data.md](./all_nodes_data.md) | Historical joined-node public snapshot, join upsert behavior, quit retention, and SyncNetwork refresh rules |
| [deposit_withdraw_and_risk_control.md](./deposit_withdraw_and_risk_control.md) | Deposit and withdrawal lifecycle across Relay and Wallet, relay account ledger, and risk control checks |
| [deposit-withdraw-only-networks.md](./deposit-withdraw-only-networks.md) | Deposit and withdrawal only network configuration, processing, BenefitAddress |
| [task_fee_charge_and_settlement.md](./task_fee_charge_and_settlement.md) | Task fee charge, refund, settlement split, and rounding rules in relay account ledger |
| [delegated_staking.md](./delegated_staking.md) | Delegation state sync, total-staking selection impact, income split, and delegated staking API surface |
| [historical_and_estimated_delegation_apr.md](./historical_and_estimated_delegation_apr.md) | Historical delegation APR and estimated next delegation APR definitions, difference, and calculation |
| [stakeable_node_list_filter_and_sorting.md](./stakeable_node_list_filter_and_sorting.md) | Snapshot-backed filtering and sorting for the Portal stakeable node list |
| [delegated_staking_slash.md](./delegated_staking_slash.md) | Batched delegated slash ownership, pagination, audit, and recovery requirements |
| [node-multi-chain-events.md](./node-multi-chain-events.md) | Node join network ownership, multi-chain blockchain processor guards, and join-time staking state rebuild |
| [relay_account_event_cache_flow.md](./relay_account_event_cache_flow.md) | End-to-end relay account flow from event creation to in-memory cache mutation and DB projection for task and withdraw paths |
| [portal_netstats_chart.md](./portal_netstats_chart.md) | Portal netstats chart inventory, data sources, and aggregation logic |
| [network_flops.md](./network_flops.md) | Network FLOPS configuration, background aggregation, API response path, GPU matching, and VRAM estimation |
| [emission.md](./emission.md) | Emission week boundaries, task fee allocation, vesting creation and release, and chart aggregation |
| [emission_estimation.md](./emission_estimation.md) | Current-week estimated upcoming emission calculation, snapshot refresh, and API exposure |
| [monitoring.md](./monitoring.md) | Prometheus metric definitions, task delivery and node last-seen tracking, and the AWS AMP/AMG deployment runbook |

## Model Compatibility Authority

The Crynux AS OpenAI-compatible flow, canonical task ownership boundaries, and public response normalization MUST use `crynux-as/docs/model-compatibility/` in the standalone AS repository as their authority. Bridge legacy endpoint behavior and raw-task transport boundaries MUST use `crynux-bridge/docs/model-compatibility/`.

Prompt rendering, chat templates, processor behavior, tools and tool history inside model input, thinking template controls, AutoClass, remote `auto_map`, execution backends, generation, and raw decoding MUST use `gpt-task/docs/model-compatibility/` in the standalone gpt-task repository as their authority.

Relay documentation MUST retain Relay-owned validation, persistence, scheduling, transport, and task lifecycle protocols. It MUST NOT duplicate or redefine Bridge API adaptation or gpt-task execution facts. Model pages MUST NOT be implemented as Relay runtime model-ID allowlists.

## Architecture Document Scope

[architecture.md](./architecture.md) MUST stay concise and programmatic.

It MUST describe only the system boundary, major components and their responsibilities at a high level, and terminology rules for the Relay service and configured blockchain networks.

It MUST NOT contain specialty-topic contracts such as task error reporting, timeout tables, fee ledger rules, validation comparison algorithms, or other implementable detail owned by another document in the Documentation Index.

All such detail MUST go into the dedicated document that owns the topic. When architecture names a component or flow, it MUST link to that dedicated document instead of restating its rules.

## Doc Update Requirements

When updating documentation files:

1. Read the entire document first to understand its structure, sections, and flow
2. Find the most appropriate location to integrate new content based on:
   - Logical relationship with existing sections
   - Document flow and narrative
   - Where readers would naturally expect to find the information
3. Integrate new content into the dedicated normative section that owns the topic
4. Do NOT simply create a new top-level section and place all new content there
5. Only create a new section if the topic is truly distinct from all existing content
6. Do NOT add detail into [architecture.md](./architecture.md); follow Architecture Document Scope above
7. Do NOT introduce a new feature by appending it to an example list, an illustrative phrase, an index blurb, an overview paragraph, or any other summary-style text. Write the full contract in the dedicated document or section that owns the topic. Update a summary or index line only when that line's own wording must change to stay accurate, and keep it as a short pointer rather than a growing feature catalog
8. Overview paragraphs and document introductions MUST describe the document's own scope. They MUST NOT list every related specialty document or restate specialty-topic rules. Link to a dedicated document only when the reader needs that pointer to navigate, and keep the pointer short

Write documentation as a specification.

Documentation MUST state clear, final decisions and requirements.

Documentation MUST NOT include:
- Recommendations or advice.
- Options or alternatives.
- Speculation or uncertainty.
- Future-facing placeholders.

Documentation MUST use definitive language that can be implemented and tested:
- Requirement keywords: MUST, MUST NOT, SHALL, SHOULD. Use SHOULD only when a requirement level is intended.
- Exact behavior, constraints, and interfaces.

## Architecture Terminology Requirements

Documentation MUST follow [architecture.md](./architecture.md) for system boundary and terminology.

Crynux Relay is one off-chain Relay service that works with multiple configured blockchain networks. Documentation MUST NOT describe this as multiple Relay networks.

The term `network` in blockchain-facing features MUST mean blockchain network unless the document explicitly defines another scope. Documentation MUST use `blockchain network` or `node current blockchain network` when precision is required.

Documentation MUST NOT use `Relay network`, `current Relay network`, `node Relay network`, or `task network` to mean a blockchain network. Tasks are scheduled and dispatched by Relay and are not partitioned by blockchain network.

## Chat Content Isolation

Documentation MUST be generated from task requirements and authoritative project sources only.
User chat instructions about removing content are editing actions, not document content.
The final document MUST NOT restate removal instructions.
If a content type is removed, it must be absent from the final document.

Example chat cycle:
- AI draft includes setup commands.
- User says remove setup commands and keep only flow.
- Wrong final doc line: This document does not include setup commands.
- Right final doc line: Run the flow in order: prepare environment, start services, execute deposit and withdraw, then verify results.
