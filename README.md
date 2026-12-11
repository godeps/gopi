# GoPi

**A Go-native, embeddable and durable agent harness.**

GoPi provides a provider-neutral model API, an ordered tool-calling agent loop,
persistent execution, session/context management, explicit tool authorization,
Skills and MCP integration. It can run inside a Go application, or independently
using a SQL-backed task store, durable conversation inbox and bounded worker pool.

**Stable SDK: [v1.0.0](https://github.com/godeps/gopi/tree/v1.0.0).**
The stable Go SDK contract is defined in [v1 compatibility](docs/v1-compatibility.md). Stable production interfaces and TypeScript Pi parity are
tracked in [issue #1](https://github.com/godeps/gopi/issues/1).

GoPi is derived from Phi v0.30.5 under the MIT license. Its design also follows
TypeScript Pi's separation of AI, Agent Core, Harness and Durable execution.
The native standalone interactive CLI is cmd/gopi and uses the public SDK.
The inherited Phi TUI and the public Runner now share the same model/tool
round state machine. The TUI still owns its local JSONL storage and rendering;
full SQL-backed legacy session migration is not claimed.

## Why GoPi

- Native Go integration without a Node.js runtime or an agent subprocess.
  JavaScript compatibility is an optional host-provisioned QuickJS carrier.
- One provider implementation for independent AI calls and the SDK agent loop.
- SQL checkpoints, stable effect identities, fenced worker leases and replay.
- SQLite for local execution; PostgreSQL for shared multi-worker execution.
- Explicit model endpoints, credentials, tools, permissions and resource roots.
- Host-owned integration: applications can keep their existing task, identity,
  authorization, and memory systems instead of adopting another authority.

## Architecture

```mermaid
flowchart TD
  Apps["Go applications / host services / independent consumers / cmd/gopi"]
  Host["Host-owned Checkpoints and authorization"]
  Agent["agent: turn lifecycle"]
  Core["gopi: public checkpointed Runner and shared turnloop"]
  TUI["Legacy Phi TUI: local session adapter"]
  TUI --> Core
  AI["ai: provider/model catalog and explicit Source"]
  Model["OpenAI / Responses / Anthropic / Gemini / PXB / custom"]
  Session["session: JSONL history, fork, compaction"]
  Resources["tools / workspace / skills / MCP / PXB"]
  Code["codemode: plans / host-owned JS sandbox / replay"]
  Telemetry["telemetry: usage, verified charge receipts, OTel"]
  Temporal["scheduler/temporal: optional workflow adapter"]
  Conversation["conversation: persistent ordered inbox and history"]
  Subagent["subagent: explicit child scope and lifecycle"]
  Task["task: RunOnce / bounded worker pool"]
  Durable["durable: tasks, cancellation, leases, context, receipts"]
  SQL["SQLite / PostgreSQL"]
  Apps --> Agent --> Core
  Apps --> Task --> Core
  Apps --> Temporal --> Task
  Apps --> Code --> Durable
  Core -. observations .-> Telemetry
  Durable -. committed usage .-> Telemetry
  Apps --> Conversation --> Durable
  Apps --> Subagent --> Durable
  Apps --> Session
  Apps --> Resources
  Core --> AI --> Model
  Core --> Host
  Task --> Durable --> SQL
  Core --> Durable
  Resources -. explicit authorized tools .-> Core
```

The host and standalone checkpoint routes are alternatives for a given run.
Do not create a second execution ledger for an operation already owned by the
host. JSONL history is not the SQL effect ledger.

## Public packages

| Package | Responsibilities |
| --- | --- |
| `github.com/godeps/gopi` | Ordered agent loop, checkpoint contract, detailed result and events |
| `ai` | Independent completion, streaming, compaction, model registry and caller-owned Source |
| `agent` | Single active turn, cancellation, wait and step-bound steering |
| `durable` | SQL checkpoints, fenced tasks, cancellation barriers, signals, compaction and billing receipts |
| `task` | RunOnce and bounded worker pool with lease renewal, reconciliation and result commit |
| `conversation` | Durable FIFO, committed history, atomic next-turn admission, SQL context compaction and model switching |
| `subagent` | Explicitly authorized, fenced child creation, model-facing spawn/wait/status and durable wake |
| `session` | Single-writer JSONL session, full history, context, fork and compaction |
| `tools` | Explicit roster, argument validation, authorization and dispatch |
| `tools/workspace` | Explicitly scoped read/list and digest-checked write/edit with verifiable receipts |
| `skills` | Explicit read-only catalog and bounded resource access |
| `mcp` | HTTP and host-provisioned stdio discovery and authorized structured tool calls |
| `extension` | Host-controlled middleware and authorized PXB tools, model sources, commands, lifecycle events, intercept proposals and bounded UI notices |
| `ext/go` and `ext/go/pxb` | In-module Go extension author SDK and PXB wire protocol |
| `scheduler/temporal` | Optional Temporal workflow/activity adapter over exact SQL task IDs |
| `codemode` | Deterministic tool plans and host-supplied JavaScript sandbox with durable call/output checkpoints |
| `telemetry` | Explicit OTel observer and usage-based cost estimation |
| `cmd/gopi` | Interactive SQLite-backed chat, coding workspace, tasks and newline-delimited JSON RPC |

## Installation

GoPi is a private GitHub module. Configure authorized Git access for your
environment; do not embed tokens in source or command lines.

```sh
export GOPRIVATE=github.com/godeps/*
go get github.com/godeps/gopi@v1.0.0
```

Go 1.26.3 or newer is required by the module. The release was verified with
Go 1.27 on Linux. There is no claim yet of completed Windows/macOS runtime
acceptance.

### Standalone example

```sh
git clone https://github.com/godeps/gopi.git
cd gopi
go checkout v0.4.0
go run ./examples/sdk
go run ./cmd/gopi version
```

The example uses a loopback model fixture, one explicitly authorized echo
tool, a temporary SQLite database and a persisted task. It needs no paid model
account and makes no external tool calls.

```text
task=demo state=succeeded answer="hello GoPi" model_steps=2 tool_steps=1
```

### AI without an agent

```go
c, err := ai.New(ai.Config{
    Model: ai.ModelConfig{
        Name: "your-model", API: ai.OpenAI,
        BaseURL: endpoint, APIKey: key,
    },
})
if err != nil { return err }
msg, err := c.Complete(ctx, ai.Request{
    History: []ai.Message{{Role: ai.RoleUser, Content: "Hello"}},
}, false, nil)
```

Use `ai.Catalog` to register explicit providers, model capabilities and
credential resolvers. No automatic global credential search is performed.
The configured provider protocol can be Chat Completions, Responses,
Anthropic or Gemini. Other providers require explicit adapter work.

### Agent embedded in a host

```go
runner, err := gopi.New(config)
if err != nil { return err }
answer, err := runner.Run(ctx, request, checkpoints)
```

`RunDetailed` returns the final message, observed messages, logical model
and tool step counts and reported usage. `OnDelta` is provisional;
`OnEvent` is a synchronous observation and can repeat during replay.
A host-supplied checkpoint implementation must commit model output and
tool intents before execution, fence concurrent owners and reconcile
uncertain effects. See the public interfaces and [SDK example](examples/sdk).

### Standalone durable worker

Open a store with `durable.OpenSQLite`, or use `durable.New` with a
caller-owned `database/sql` PostgreSQL pool. Submit an immutable request with
`task.SubmitAgent`, configure a `task.Worker` with an explicit model/tool
factory, then invoke `RunOnce`. A worker claims only its configured execution
version and renews its lease while running. Call `Worker.Serve` with an explicit
concurrency and polling interval to run a bounded pool in the current process.
A settled task failure does not stop other tasks; infrastructure errors stop
the pool rather than silently retrying uncertain effects.

### Durable conversation and follow-up

```go
c, err := conversation.New(ctx, store, durable.ConversationSpec{
    ID: conversationID, Binding: bindingDigest, Version: executionVersion,
    Initial: gopi.Request{System: systemPrompt, Tools: authorizedTools},
})
if err != nil { return err }
_, err = c.Prompt(ctx, stableInputID, gopi.Message{
    Role: gopi.RoleUser, Content: "First request",
})
if err != nil { return err }
_, err = c.FollowUp(ctx, nextStableInputID, gopi.Message{
    Role: gopi.RoleUser, Content: "Continue",
})
```

The next task is materialized only after the active task commits. On success,
GoPi reconstructs the transcript from actual model/tool checkpoints, verifies
the supplied result, and atomically commits conversation history, the task
terminal event, and the next request. A blocked task holds the queue; a failed
or cancelled task pauses it until explicit host resumption. Pending inputs
can be cancelled before admission. Reopening a conversation preserves the
stable ID and input order. Conversation model/tool configuration is pinned;
the host may compact SQL context or switch the pinned model binding/version
at an idle, unpaused, empty-inbox boundary using an optimistic context digest.
Original committed history remains queryable. Retained normalized messages
have obsolete provider continuation state removed. Summary generation uses a pre-dispatch ledger, pins the snapshot and model
binding, and never reissues a claimed attempt. Use CompactDurable for an
explicit summary binding and receipt reconciliation.
The current implementation stores full request snapshots for replay and has
not been optimized for unbounded conversation storage.

### Subagents and optional parallel tools

Use `subagent.New(store, authorize)` and `Controller.Spawn` with the parent's
current lease and a stable child key. The caller supplies a separately scoped
request and budget binding; a child does not inherit parent grants. Status,
list and durable wait are available. With the explicit `DelegationPolicy`
and `subagent.Tools()` roster, a model can propose child creation, status
and wait. Creation and its receipt commit atomically; a pending wait releases
the parent worker. Child completion wakes the parent; the resumed turn replays
its existing model checkpoint. Child binding and request are resolved by the
host, never inherited from the parent's grant.

The SDK can opt into an all-read tool batch via `durable.Options.ParallelRead`
and `MaxParallel`. Only a host-classified side-effect-free and independent
batch runs concurrently. Mixed or unclassified batches remain serial, and
individual executors must still authorize every call. Each operation retains
its own SQL claim and receipt, and the loop returns receipts in original model
order. The default remains sequential, including for existing Hobby adapters.

## Execution semantics

```mermaid
stateDiagram-v2
    [*] --> queued
    queued --> running: claim
    running --> running: expired lease takeover
    running --> waiting: signal / child
    waiting --> queued: signal / child completion
    running --> sleeping: absolute deadline
    sleeping --> running: deadline claim
    running --> blocked: unknown effect
    blocked --> queued: explicit resume
    running --> succeeded
    running --> failed
    running --> cancelled: cooperative stop / settled effects
    queued --> cancelled
    waiting --> cancelled
    sleeping --> cancelled
    blocked --> cancelled: settled effects
```

- Stable request identity and execution version are pinned at admission.
- A model checkpoint stores the complete response and ordered tool intents.
- A stable operation ID is claimed before tool dispatch.
- An ambiguous external response is reconciled; no blind repeat is performed.
- Task claims use the database clock and monotonically increasing epochs.
  A stale worker cannot commit another model or tool checkpoint.
- Signals have idempotent identities and stable read keys. A child completion
  can wake its waiting parent. Sleeping tasks become claimable at their deadline.
- Terminal task result and event commit in one transaction. Unresolved model
  or tool effects block a terminal result.
- A lease cannot retract an already-dispatched external request. External
  systems still need idempotency and reliable reconciliation.

Cancellation is cooperative for running work. `RequestCancellation`
commits an idempotent barrier against new effects. Already-claimed effects
can settle or reconcile; an unknown effect prevents terminal cancellation.
`CancelTask` remains the immediate non-running cancellation primitive.
Child cancellation is explicit, not an automatic recursive revocation.
These primitives are not a multi-tenant authorization system.

## Sessions, tools and resources

JSONL sessions support explicit memory/file creation, reopen, history, fork
and compaction. New SDK files are private and appends are synced; callers
must enforce exclusive cross-process access. Compaction preserves the
underlying transcript and rejects truncated or stale summaries.

The tool registry requires a host validator and authorization callback.
Register only schemas the current caller may see. Skills read only
explicit roots and bounded resources. Public MCP uses an explicit HTTP client,
validates response identity, does not follow redirects, and authorizes every
tool call. MCP stdio and PXB extensions accept an explicitly host-provisioned
duplex stream; the host owns process launch, isolation, environment and
cleanup. The PXB library connection exposes registered tools and denies
peer-initiated host requests. `ModelSource` routes extension-owned models
through the public Runner; `CallCommand` and `Emit` require explicit host
authorization. A command Submit value is a proposal, never an implicit turn.
`Intercept` returns authorized proposals and `GateTools` supplies a deny-only
gate that refuses rewrites of an already committed intent. The optional
buffered UI channel carries bounded notifications; host capability RPCs are
still denied. PXB acknowledged failures settle as failed receipts; transport
errors remain uncertain. Full legacy TUI SQL storage and package installation
parity are not claimed.
No shell, arbitrary filesystem, process or plugin is automatically enabled.

## Standalone CLI and RPC

```sh
go build -o gopi ./cmd/gopi
./gopi run --db agent.db --id greeting-1 --prompt "Hello" \
  --endpoint http://127.0.0.1:8080 --model my-model --account local
./gopi status --db agent.db --id greeting-1
./gopi events --db agent.db --id greeting-1
```

For an authenticated endpoint, supply `--key-env NAME` and set that
environment variable outside the command. `submit` enqueues without running;
`work` claims the exact task. Repeating the same run ID and immutable request
returns its existing result. `cancel` and `resume` are explicit state
operations. A blocked task is not silently reissued. Inspect the returned
task state; successful CLI transport does not imply model success.
The CLI deliberately starts with an empty tool roster and never discovers
ambient credentials, plugins or shell access. A host can expose an explicit
workspace, read-only by default, and opt into digest-checked write/edit.

```sh
./gopi chat --db /path/outside/workspace/agent.db --id coding-1 \
  --endpoint http://127.0.0.1:8080 --model my-model --account local \
  --workspace /path/to/trusted/repo --write
```

Use /history, /status, /work, /resume and /quit. The same conversation ID
retains history across invocations. The workspace adapter rejects symlink
paths, reserved metadata paths, oversized files and stale digests. The
caller must own the workspace and prevent hostile concurrent changes;
it is not an OS sandbox. The adapter never exposes a shell. Use send
with an explicit --input-id for idempotent scripted conversation input.

```sh
printf '%s\n' '{"method":"status","id":"greeting-1"}' | ./gopi rpc --db agent.db
```

RPC is a local stdio JSON-line interface, not a network server. The trusted
caller owns database access. The legacy interactive Phi TUI shares the
round state machine but retains its local session storage.

## Optional Temporal orchestration

Register `scheduler/temporal.Register` with an explicitly configured Temporal
worker and `Activities{Store, Resolve}`. Start `WorkflowName` with a versioned
`Input.Ref`. Workflow history carries IDs and status; activities use
`Worker.RunTask` and the existing SQL lease/effect authority. The workflow
polls/wakes, schedules child workflows, and periodically continues as new.
The host admits and schedules root tasks; automatically admitting every
successor or repairing failed child workflows requires host orchestration.

## Bounded Code Mode

`codemode.Run` composes an explicit tool roster into a deterministic plan of
at most 64 steps. A JSON argument may reference an earlier receipt with
`{"$receipt":0,"$pointer":"/field"}`. The plan and resolved arguments become
immutable synthetic checkpoints before dispatch through the ordinary
authorized tool path. Failure/uncertainty stops the plan. This is a bounded
declarative composition engine. `codemode.RunScript` additionally accepts an
explicit `Sandbox` implementation. `StreamSandbox` uses a host-provisioned
JSONL carrier. The optional pinned QuickJS/WASM adapter at
[conformance/pi/sandbox/quickjs.mjs](conformance/pi/sandbox/quickjs.mjs)
executes JavaScript with bounded memory/time and only the caller's tool roster.
GoPi checkpoints each ordinal, script identity and resolved argument before
dispatch, and also checkpoints final output. Recovery re-executes the script
and reuses completed receipts; divergent traces fail closed. This is not
an arbitrary VM instruction snapshot or full TypeScript Code Mode parity.
No executable is implicitly launched by the Go SDK.

## Observability and durability boundaries

`Store.ModelUsage` exposes one committed usage observation per run/model
step; pending or ambiguous dispatches are excluded. `telemetry.Cost` estimates
cost using caller-supplied, versioned token prices and reports coverage.
`telemetry.NewObserver` records content-free events and durations through
caller-owned OTel instruments; no exporter starts implicitly. Logical usage
totals and event observations are not provider billing receipts. Replay does
not add another committed usage observation. `RecordBillingReceipt` records
caller-verified provider invoice/charge evidence, keyed by provider, account
and receipt ID, including an unresolved model step. Conflicting evidence is
rejected; actual invoice discovery and verification remain host-owned.
The task event log is cursor-addressable and committed in SQL; stream deltas
are not. The standalone task store, SQL conversation history and model/tool ledger share one database.
Conversation success, terminal task event and next-turn admission are atomic.
They do not atomically commit JSONL history or an application's business state. The host retains account isolation, grants, budgeting, memory policy
and any external operation authorization.

## Current capability matrix

| Capability | v1.0.0 status |
| --- | --- |
| AI protocols, explicit catalog, model streaming | Implemented |
| Ordered Agent Core and detailed results | Implemented; public Runner and legacy TUI share round ordering |
| Provider stream completeness | Strict durable terminal/partial-tool checks for all four built-in protocols |
| In-process turn lifecycle and steering | Implemented |
| Local session/history/fork/compaction | Implemented |
| Authorized tools, read-only Skills, HTTP and host-managed stdio MCP | Implemented |
| SQLite/PostgreSQL checkpoints and fenced task leases | Implemented |
| Signals, sleep, parent/child wake and event cursor | Implemented |
| Worker.RunOnce and bounded Worker.Serve | Implemented |
| Persistent conversation follow-up queue | Implemented: SQL FIFO and atomic success commit |
| Safe parallel read-tool batches | Implemented: explicit all-read classification only |
| Durable subagent orchestration | Implemented: host-scoped model-facing spawn/wait/status |
| SQL context compaction and model switching | Implemented: explicit idle-boundary CAS and preserved history |
| Public extension/PXB | Authorized tools, model Source, commands/events, intercept proposals and UI notices; durable intent immutability preserved |
| Local scheduler / worker pool | Implemented: caller-driven bounded Serve |
| Temporal adapter | Implemented: exact-task activities and child workflows; live-service smoke verified |
| Standalone CLI/RPC | Implemented: interactive persistent chat, task operations, scoped coding tools |
| Code Mode | Implemented: deterministic plans, optional real QuickJS adapter, nested receipt replay |
| Pricing/OTel | Implemented: logical usage, price estimates, verified external charge records and explicit observer |
| Durable cancellation/compaction | Implemented: barriers, pre-dispatch summary ledger and reconciliation |
| Cross-language Pi parity | Eleven executed common scenarios against actual TS Pi v1.9.1; full upstream suite not claimed |
| Legacy JSONL migration | Explicit settled-branch import to SQL with source provenance, original history and active context |
| Stable SDK and schema evolution | v1 compatibility contract; actual released RC2 database/checkpoint replay tested |
| Charge audit | Recorded charge totals, missing receipts and unknown outcomes separated; invoice completeness remains host-owned |
| Long-run quality | 30 real-model turns with two summaries/reopens; prior 1,000 synthetic turns |

## v1.0 release scope and ongoing parity

GoPi v1.0.0 stabilizes the native Go SDK, durable SQL execution and the
public CLI/RPC. The original [TypeScript Pi parity task #1](https://github.com/godeps/gopi/issues/1)
continues as a separate compatibility backlog: GoPi is not a drop-in clone
of all TypeScript APIs or the inherited Phi TUI. The v1 contract does not
certify the entire upstream test suite, legacy UI/plugin installation
compatibility, or provider invoice completeness. See [v1 compatibility](docs/v1-compatibility.md)
and [release evidence](docs/sdk-v1-acceptance.md).
No automatic provider grants, shell execution, extension installation or
billing credentials are introduced.

Hobby main (PR #182, 7f06552175e7) consumed the released rc.2 module,
deployed successfully with WKim v0.1.4 and passed real-model native smoke.
This is prior-release deployment evidence; the v1.0.0 consumer upgrade is
recorded independently.

### Offline legacy session migration

Stop the old writer and settle all legacy external effects first. Select
an explicit JSONL transcript and new authorized provider/account scope.
The importer keeps the original selected branch, its active model
context and source digest, removes provider-native continuation state
from the new active context, and does not create old task/effect receipts.

```sh
./gopi import-session --db agent.db --id imported \
  --session-file /path/to/settled-session.jsonl \
  --endpoint http://127.0.0.1:8080 --model my-model --account local
./gopi chat --db agent.db --id imported \
  --endpoint http://127.0.0.1:8080 --model my-model --account local
```

Or use `session.ImportSQL` with an explicit `durable.ConversationSpec`.
Repeat imports are idempotent; changed snapshots, existing unrelated IDs,
unfinished turns and orphaned tool results are rejected. The legacy
file is untouched. This is a selected-branch migration, not an automatic
live TUI storage rewrite or recovery of old uncertain effects.

## Runtime reliability

The durable HTTP provider adapters now require protocol-specific completion
markers and reject tool-bearing truncated responses, including a tool
introduced by the final incomplete Chat Completions chunk. Incomplete
responses do not become a dispatchable tool checkpoint. Local legacy
adapters retain their own compatibility and session rendering policies.

See [v1.0 acceptance evidence](docs/sdk-v1-acceptance.md) and [rc.2 baseline](docs/sdk-v1-rc2-acceptance.md).
The independent PostgreSQL fixture includes an actual process exit after
an external effect commit; a replacement worker recovers that receipt,
honors a concurrent cancellation barrier, and does not repeat the write.

## v1.0.0 release evidence

The stable tag points at 85185e5, merged via PR #10. All four manual
[CI jobs](https://github.com/godeps/gopi/actions/runs/48748757459)
passed on code commit 4571469; the merged code tree is identical.
A separate module downloaded the published v1.0.0 with no source
replacement and recovered an unfinished checkpoint from a database
created by the released rc.2 module, without a provider request.
The real-model 30-turn test passed with two summaries/reopens, four
correct fact/correction recalls and 60 original messages preserved.
All four independent PostgreSQL 16 consumer contracts passed.
See [the stable release](https://github.com/godeps/gopi/releases/tag/v1.0.0)
and [acceptance details](docs/sdk-v1-acceptance.md).

## Development and validation

```sh
go test ./...
go test -race ./ ./ai ./agent ./durable ./task ./session ./conversation ./subagent ./tools ./tools/workspace ./skills ./mcp ./extension ./codemode ./telemetry ./scheduler/temporal ./cmd/gopi ./conformance
CGO_ENABLED=0 go build ./ ./examples/sdk ./cmd/gopi
go run ./examples/sdk
go run ./cmd/gopi version
```

Earlier rc.1 acceptance: 106 Go test-bearing packages passed, 18 Race
packages passed, CGO-disabled build and offline SDK example passed. Actual
TS Pi v1.9.1 (commit 85d8aa1104042064da11f68c1f77cbd931dbb769) matched six
normalized scenarios, including SQLite FIFO close/reopen. The optional
QuickJS test executed two tools and replayed without duplicate dispatch.
All four manually dispatched [CI jobs](https://github.com/godeps/gopi/actions/runs/48728267165)
passed, including native macOS and Windows public SDK tests/builds and the
pinned upstream/QuickJS comparison. Candidate SQLite 1,000-turn continuity
passed (2,000 messages, 76.48 s test duration). The Hobby e65dfb3 runtime,
conformance and targeted Host tests plus candidate binary build passed
against the candidate source via a test-only module replacement.
See [candidate evidence](docs/sdk-v1-rc1-acceptance.md) for exact scope.

v0.4.0 acceptance: 104 test-bearing packages passed, 16 package Race checks
passed, CGO-disabled build and standalone SDK example passed, PostgreSQL 16
cross-pool consumer tests passed, and a live disposable Temporal 1.28.2
parent/child workflow completed with the expected model call counts.
See [v0.4 acceptance evidence](docs/sdk-v040-acceptance.md).

v0.3.0 acceptance: 96 test-bearing packages passed, all 11 public packages
passed race checks, PostgreSQL 16 cross-pool task and conversation tests passed,
and the subprocess-exit recovery test resumed without a second model call.
A 1,000-turn synthetic SQLite conversation completed with 2,000 committed
messages (74.85 s in this run). See [v0.3 acceptance notes](docs/sdk-v030-acceptance.md).
The v0.2.0 baseline is documented in [prior acceptance notes](docs/sdk-v020-acceptance.md).
Synthetic model fixtures verify runtime semantics, not LLM quality. Full
upstream compatibility, larger real-model quality samples, actual provider
invoice verification and full legacy TUI/extension compatibility remain
open follow-up work; the SDK does not claim those capabilities.

The [PostgreSQL external consumer fixture](conformance/testdata/postgres_consumer_test.go)
requires a disposable database and pgx/v5; do not point it at application data.

GitHub Actions is **manual-only**. Use **Actions → GoPi SDK → Run workflow**,
or `gh workflow run gopi-ci.yml --ref main`. Pushes and pull requests do not
start CI. The workflow runs read-only repository checks and does not publish
or deploy a release. Historical upstream workflow files are not active.

## License

MIT. See [LICENSE](LICENSE). Attribution and upstream history are preserved;
the original Phi product README is not used as GoPi's project documentation.
