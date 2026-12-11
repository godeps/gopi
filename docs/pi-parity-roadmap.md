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

## Progress after v0.4.0

Delivered: SQL context compaction and model switching; model-facing
durable child spawn/status/wait; host-provisioned stdio and public PXB
tool connections; the unified root Go extension module; Temporal adapter;
standalone SDK-based task CLI/RPC; bounded declarative Code Mode; committed
usage receipts, pricing estimates and explicit OpenTelemetry instruments.
Linux full-suite/Race, PostgreSQL and live Temporal smoke evidence is in
[the v0.4 acceptance report](sdk-v040-acceptance.md).

Remaining v1.0 release gates:
- Full interactive coding-agent CLI and legacy extension command/model/UI
  integration through the shared public runtime.
- Complete upstream TypeScript Pi comparative fixture suite at a pinned
  revision, including behavior and performance evidence; bounded declarative
  Code Mode does not establish arbitrary-code compatibility.
- Live-provider context recall/compaction quality; provider invoice
  reconciliation and complete distributed failure/cancellation tests.
- Windows and macOS native runtime tests; controlled upgrade of Hobby and
  its live main-conversation regression. Prior synthetic 1,000-turn evidence
  is useful but is not live-model quality evidence.

The release is deliberately not tagged v1.0.0 until these gates are verified.


## v1.0.0-rc.1: runtime candidate

Delivered in this increment: explicit model Source and authorized PXB model,
command and event APIs; interactive persistent CLI and scoped coding tools;
real QuickJS sandbox adapter and durable script call/output replay; persisted
cancellation barrier; summary attempt ledger and external billing receipts;
six executable common traces against actual pinned TypeScript Pi v1.9.1.
See [candidate acceptance](sdk-v1-rc1-acceptance.md).

Final v1.0 is not equivalent to this candidate. The broader upstream
test suite, legacy TUI and full extension/interception compatibility,
production/provider quality and billing reconciliation, broader distributed
fault testing, and Hobby controlled deployment remain gates
until evidenced. Do not treat the optional external JavaScript adapter
as a native JavaScript interpreter or claim arbitrary VM-state replay.


Candidate native macOS/Windows public SDK checks passed, together with the
Linux and pinned upstream jobs in manual run 48728267165. Candidate
synthetic 1,000-turn continuity passed. Hobby e65dfb3 targeted compatibility
and build passed in a detached worktree; no deployment is claimed.

## v1.0.0-rc.2: release hardening

- Shared model/tool round coordinator for the public Runner and legacy TUI;
  local TUI persistence remains JSONL rather than SQL.
- Public authorized PXB intercept proposals and deny-only gates, bounded
  UI notifications, acknowledged-failure vs transport-uncertainty receipts.
- Strict terminal handling for four built-in HTTP model adapters, including
  missing terminal and truncated tool calls.
- Ten actual TS Pi v1.9.1 normalized comparisons, including unknown/invalid/
  denied/failed tools.
- Real PostgreSQL 16 external-effect process exit and cancellation recovery:
  one external commit, one recovered receipt, no repeated dispatch.
- Opt-in real model synthetic recall after durable summary and SQLite reopen:
  two facts retained, five chat calls, one summary attempt.

Full upstream suite/legacy SQL persistence parity, larger live-quality
coverage and actual provider invoice verification are not inferred from
these scoped checks. Manual CI 48730971433 passed 4/4 jobs. Hobby PR #182
(7f06552) consumes the released rc.2 module with WKim v0.1.4; controlled
deployment, data preservation, readiness and real-model native smoke
(12/12 technical and content, 4/4 cases, 2/2 reconnects, 1/1 relogin) passed.
The scoped integration gate is closed; the overall v1.0 gate remains open.


## v1.0.0 stable native SDK — released

The independently supported SDK scope and compatibility obligations are
now frozen in [v1 compatibility](v1-compatibility.md). Stable tag v1.0.0
points at 85185e5 (PR #10). This release adds settled legacy transcript
import, serialized transactional schema initialization, charge audit,
an actual rc.2-to-v1 upgrade test, eleven executed TS comparisons and
30 live synthetic turns with two summary/reopen boundaries. The final
manual CI run 48748757459 passed 4/4 jobs. Published-module upgrade
acceptance passed without a local replacement.

Issue #1 remains open: the original broader upstream compatibility
objective has not been fully achieved. Legacy TUI automatic SQL
migration/UI and installer parity, full upstream suite, independently
verified actual provider invoices and broader live-quality evaluation
remain follow-up work. Stable SDK release does not certify those items.
Hobby remains on its independently validated rc.2 deployment.
