# GoPi

**A Go-native, embeddable and durable agent harness.**

GoPi provides a provider-neutral model API, an ordered tool-calling agent loop,
persistent execution, session/context management, explicit tool authorization,
Skills and MCP integration. It can run inside a Go application, or independently
using a SQL-backed task store and caller-driven workers.

**Current release: [v0.2.0](https://github.com/godeps/gopi/tree/v0.2.0).**
The SDK is pre-1.0. Stable production interfaces and TypeScript Pi parity are
tracked in [issue #1](https://github.com/godeps/gopi/issues/1).

GoPi is derived from Phi v0.30.5 under the MIT license. Its design also follows
TypeScript Pi's separation of AI, Agent Core, Harness and Durable execution.
The inherited CLI is maintained as a legacy consumer, not the definition of
the GoPi SDK.

## Why GoPi

- Native Go integration without a Node.js runtime or an agent subprocess.
- One provider implementation for independent AI calls and the SDK agent loop.
- SQL checkpoints, stable effect identities, fenced worker leases and replay.
- SQLite for local execution; PostgreSQL for shared multi-worker execution.
- Explicit model endpoints, credentials, tools, permissions and resource roots.
- Host-owned integration: applications can keep their existing task, identity,
  authorization, and memory systems instead of adopting another authority.

## Architecture

```mermaid
flowchart TD
  Apps["Go applications / host services / independent consumers"]
  Host["Host-owned Checkpoints and authorization"]
  Agent["agent: turn lifecycle"]
  Core["gopi: shared agent loop, messages, events, usage"]
  AI["ai: provider/model catalog and protocols"]
  Model["OpenAI / Responses / Anthropic / Gemini"]
  Session["session: JSONL history, fork, compaction"]
  Resources["tools / skills / mcp"]
  Task["task: caller-driven worker"]
  Durable["durable: tasks, signals, leases, effect receipts"]
  SQL["SQLite / PostgreSQL"]
  Apps --> Agent --> Core
  Apps --> Task --> Core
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
| `ai` | Independent completion, streaming, compaction and provider/model registry |
| `agent` | Single active turn, cancellation, wait and step-bound steering |
| `durable` | SQL checkpoints, fenced tasks, signals, sleep, parent/child relationships and event log |
| `task` | Caller-driven worker with lease renewal, reconciliation and result commit |
| `session` | Single-writer JSONL session, full history, context, fork and compaction |
| `tools` | Explicit roster, argument validation, authorization and dispatch |
| `skills` | Explicit read-only catalog and bounded resource access |
| `mcp` | HTTP discovery and authorized structured tool calls |

## Installation

GoPi is a private GitHub module. Configure authorized Git access for your
environment; do not embed tokens in source or command lines.

```sh
export GOPRIVATE=github.com/godeps/*
go get github.com/godeps/gopi@v0.2.0
```

Go 1.26.3 or newer is required by the module. The release was verified with
Go 1.27 on Linux. There is no claim yet of completed Windows/macOS runtime
acceptance.

### Standalone example

```sh
git clone https://github.com/godeps/gopi.git
cd gopi
go checkout v0.2.0
go run ./examples/sdk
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
version and renews its lease while running.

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

Cancellation is cooperative for running work. `CancelTask` only cancels
eligible non-running tasks with settled effects. These primitives are not
a multi-tenant authorization system.

## Sessions, tools and resources

JSONL sessions support explicit memory/file creation, reopen, history, fork
and compaction. New SDK files are private and appends are synced; callers
must enforce exclusive cross-process access. Compaction preserves the
underlying transcript and rejects truncated or stale summaries.

The tool registry requires a host validator and authorization callback.
Register only schemas the current caller may see. Skills read only
explicit roots and bounded resources. Public MCP uses an explicit HTTP client,
validates response identity, does not follow redirects, and authorizes every
tool call. No shell, arbitrary filesystem, MCP stdio process or plugin is
automatically enabled.

## Observability and durability boundaries

Logical usage totals and event observations are not billing receipts.
The task event log is cursor-addressable and committed in SQL; stream deltas
are not. The standalone task store and model/tool ledger share one database.
They do not yet atomically commit JSONL history or an application's business
state. The host retains account isolation, grants, budgeting, memory policy
and any external operation authorization.

## Current capability matrix

| Capability | v0.2.0 status |
| --- | --- |
| AI protocols, explicit catalog, model streaming | Implemented |
| Ordered Agent Core and detailed results | Implemented |
| In-process turn lifecycle and steering | Implemented |
| Local session/history/fork/compaction | Implemented |
| Authorized tools, read-only Skills, HTTP MCP | Implemented |
| SQLite/PostgreSQL checkpoints and fenced task leases | Implemented |
| Signals, sleep, parent/child wake and event cursor | Implemented |
| Caller-driven Worker.RunOnce | Implemented |
| Persistent conversation follow-up queue | Planned |
| Safe parallel read-tool batches | Planned |
| Model-facing durable subagent orchestration | Partial: SQL primitives |
| Public extension/PXB and stdio adapter | Planned; inherited CLI code remains internal |
| Temporal adapter and scheduler service | Planned |
| Unified GoPi CLI/RPC, Code Mode, pricing/OTel | Planned |
| Cross-language Pi parity and long-run conformance | Planned |

## Roadmap to v1.0

See [the full architecture and acceptance roadmap](docs/pi-parity-roadmap.md)
and [issue #1](https://github.com/godeps/gopi/issues/1). The release gates
include durable conversation ordering, subagent lifecycle, fenced scheduling,
safe tool concurrency, extensibility, CLI/RPC, conformance with the pinned
TypeScript Pi reference, crash injection, long conversations, cross-platform
runtime verification, and application integration. Do not label a milestone
complete without evidence.

Hobby is a separate application and remains on its independently validated
SDK version until an explicit compatibility, deployment and live-chat gate.

## Development and validation

```sh
go test ./...
go test -race ./ ./ai ./agent ./durable ./task ./session ./tools ./skills ./mcp
CGO_ENABLED=0 go build ./ ./examples/sdk
go run ./examples/sdk
```

v0.2.0 acceptance: 94 test-bearing packages passed, all nine public packages
passed race checks, a separate module imported the released version without
a local replacement, and the PostgreSQL 16 contract passed across two
connection pools. See [acceptance notes](docs/sdk-v020-acceptance.md).

The [PostgreSQL external consumer fixture](conformance/testdata/postgres_consumer_test.go)
requires a disposable database and pgx/v5; do not point it at application data.

GitHub Actions is **manual-only**. Use **Actions → GoPi SDK → Run workflow**,
or `gh workflow run gopi-ci.yml --ref main`. Pushes and pull requests do not
start CI. The workflow runs read-only repository checks and does not publish
or deploy a release. Historical upstream workflow files are not active.

## License

MIT. See [LICENSE](LICENSE). Attribution and upstream history are preserved;
the original Phi product README is not used as GoPi's project documentation.
