# GoPi: TypeScript Pi parity and Go durable runtime roadmap

Baseline: GoPi v0.1.2, Phi v0.30.5; TypeScript Pi v1.9.1 reference.
References: https://github.com/earendil-works/pi/tree/main/packages/ai,
https://github.com/earendil-works/pi/tree/main/packages/agent,
https://github.com/earendil-works/pi/tree/main/packages/coding-agent,
https://github.com/earendil-works/pi/tree/main/packages/durable.
Pi Durable is experimental. Compare observable semantics, not unstable API names.

## Architecture and safety invariants

- One provider transport implementation; public AI API and durable Runner share it.
- Existing host Checkpoints remain authoritative. Preserve v0.1 request/response
  wire identity, tool ordering and ambiguous-effect behavior.
- Caller explicitly supplies provider endpoint, credentials, tool authorization,
  workspace roots, and MCP endpoints. No implicit CLI discovery, shell,
  environment credentials, installation or network side effects.
- Provisional events are not committed effects. Replayed model/tool observations
  must not be counted as new billing. Unknown outcomes require reconciliation.
- JSONL sessions are single-writer transcript resources, not a transactional task
  ledger. SQL task/session atomic commit and fencing are a separate milestone.
- Do not migrate a live Hobby database or change its authorization contract
  until a tagged SDK has passed consumer and end-to-end acceptance.

## Acceptance matrix

| Capability | v0.1.2 | Target and evidence |
| --- | --- | --- |
| Provider-neutral AI | internal adapters, root runner | independent client, complete/stream/compact, protocol fixtures |
| Registry / catalog | none | explicit provider/model registration, credential resolver, immutable metadata |
| Core execution | ordered loop | structured result, observable step lifecycle; shared loop |
| Agent lifecycle | root Run | single active turn, status/cancel/steer; durable input queue later |
| Tools | supplied schema, host dispatch | explicit authorized registry, validation hook, deterministic roster |
| Session / context | internal JSONL | public create/open/fork/history/compaction with explicit paths |
| Skills | internal parser | scoped read-only catalog, no auto invocation |
| MCP | internal client | explicit HTTP client/transport, discovery and calls, no redirects; stdio policy later |
| Extensions | internal Phi PXB | public host-managed extension API, isolated execution |
| Follow-up / parallel tools | absent | persistent inbox; safe read parallelism and deterministic receipts |
| Durable tasks / subagents | checkpoints and parent link | task states, fenced leases, signals, sleep, cancel, child result delivery |
| Atomic commit | model/intents and tool receipts | task/session/event outbox single transaction |
| Storage/scheduling | SQLite/Postgres checkpoints | independent local and Temporal schedulers with same authority |
| Telemetry | message usage | structured events, usage, provider receipts, OTel and measured pricing |
| CLI | legacy Phi CLI | shared public SDK, RPC and safe opt-in tools |
| Cross-language conformance | none | pinned TS fixture traces, same inputs/providers, crash injection, 100/500/1000 turns |

Release phases: v0.2 SDK foundation; v0.3 session/extensions; v0.4 durable task
lifecycle; v0.5 distributed scheduling; v0.6 CLI/telemetry/Code Mode; v1.0 only
after parity, cross-platform and application acceptance. These versions are
targets, not promises that an entire phase has already shipped.

## Progress after v0.3.0

The latest README is the authoritative architecture and capability matrix.
v0.2.0 delivered the SDK foundation. v0.3.0 adds SQL durable conversation
admission, atomic checkpoint-derived history and next-turn promotion,
a bounded local worker service, fenced child-agent creation and explicit
all-read parallel tool batches.

Remaining gates: SQL session/context compaction and model switching;
model-facing durable subagent tools (including safe suspension during a
tool call), public extension/PXB and controlled stdio integration, a Temporal
adapter, a shared SDK-based CLI/RPC, Code Mode, telemetry/cost receipts,
pinned TS conformance, cross-platform runtime tests and real application
integration. Do not confuse synthetic long-run tests with model recall or
full TS parity. The v1.0 gate is not yet met.
