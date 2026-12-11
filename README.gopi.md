# GoPi — native Go durable agent SDK

Derived from Phi v0.30.5 (upstream commit 37e5ffcb6ac5e49a432b7c3dd3b99836fab76247).
The original MIT license, Git history, CLI, and model adapters are retained.
The TypeScript Pi parity roadmap is tracked in [#1](https://github.com/godeps/gopi/issues/1)
and [docs/pi-parity-roadmap.md](docs/pi-parity-roadmap.md).

## Public packages

| Package | Responsibilities |
| --- | --- |
| github.com/godeps/gopi | Shared ordered agent loop; v0.1 Run and detailed result/events |
| ai | Independent streaming/completion/compaction; explicit provider/model catalog |
| agent | Single active turn, abort, wait, step-bound steering |
| durable | SQLite/PostgreSQL checkpoint store, fenced tasks, events and signals |
| task | Caller-driven RunOnce worker with lease renewal and recovery |
| session | Single-writer JSONL sessions, fork, history, context, compaction |
| tools | Immutable schema roster, explicit validator/authorizer/executor |
| skills | Explicit read-only skill catalog and bounded resources |
| mcp | Explicit HTTP MCP discovery and authorized structured tool calls |

Only configured model endpoints and explicit authorized tool executors are
invoked. No implicit shell, filesystem access, CLI configuration, plugin
installation, process launching, or credential discovery is enabled.
Provider protocols include OpenAI Chat Completions, OpenAI Responses,
Anthropic and Gemini. Direct AI and the Agent loop share the same adapters.

## Independent local SDK example

```sh
go run ./examples/sdk
```

The example uses a loopback fixture with one authorized echo tool, a temporary
SQLite database, a persisted task, and a Worker.RunOnce invocation. It does not
consume a real model API, require a secret or contact an external service.

For a real application, configure gopi.New with a model endpoint and an explicit
credential, construct a tools.Registry with host-side schema validation and
authorization, and use task.SubmitAgent followed by task.New / Worker.RunOnce.
Use stable caller-owned task IDs, binding digests (not raw secrets), and
execution versions. Only workers configured for that version can claim a task.

For hosts that already own a durable task scheduler (including Hobby), retain
the v0.1 integration contract: Runner.Run(ctx, Request, Checkpoints).
RunDetailed returns full generated messages, final response and logical token
totals. OnEvent is a synchronous observation; replayed observations must not
be treated as additional model charges. OnDelta is provisional.

## Standalone durable semantics

- SubmitTask atomically creates immutable task and checkpoint identities.
  ClaimTask fences ownership with a monotonic epoch and database-clock lease.
  OpenTaskRun checks that lease on every model/tool checkpoint transaction.
- Worker.RunOnce runs one stored agent request, renews its lease and atomically
  commits a terminal result and task event after the loop completes. A crash
  between the final model checkpoint and task completion replays that checkpoint.
- ReceiveSignal uses a stable read key. Its wait/consume decision is atomic.
  SignalTask is idempotent for a stable ID; SleepTask uses an absolute deadline.
  WaitChild suspends the parent; the terminal child transaction wakes it.
- Unrecorded external effects require a supplied reconciler. No ambiguous model
  POST or tool write is blindly repeated. Failed/cancelled/succeeded states
  cannot hide unresolved effects. Blocked tasks require explicit ResumeTask.
  Cancellation of a running task is cooperative; CancelTask only cancels
  suspended/queued/blocked tasks whose prior effects are settled.
- TaskEvents exposes a durable cursor, separate from provisional loop events.
  Tasks are caller-scoped, not a tenancy/security system; the host must enforce
  scope, tool grants and budget. A lease is a concurrency fence, not a remote
  authorization credential. External side effects still need idempotency and
  reliable reconciliation.

The SQL task store and checkpoint store share the same database. They do not
yet atomically commit JSONL transcripts or an application's business state.
Session files are explicit single-writer resources (private new files,
immediate fsync on SDK appends). They are not the effect ledger. Session
compaction uses the existing Phi implementation and rejects truncated
summaries or commits computed against a changed branch.

## Limits and next milestones

The existing Phi CLI/PXB extensions remain internal and are not yet rebuilt on
the shared durable loop. Public MCP currently supports HTTP; stdio execution
requires a separate host sandbox/policy. The task layer provides durable
parent/child and wake primitives, but the model-facing subagent tools, persistent
conversation follow-up queue, safe parallel tool batches and full scheduler
service are not automatically implemented by Worker.RunOnce. Temporal remains
a future adapter; Hobby still owns its orchestration and authorization ledger.
No dynamic provider discovery, automatic pricing, Code Mode or OTel exporter
is claimed. See the parity matrix for the remaining work.

## Verification

```sh
go test ./...
go test -race ./ ./ai ./agent ./durable ./task ./session ./tools ./skills ./mcp
go run ./examples/sdk
```

The optional PostgreSQL external-consumer contract is
[conformance/testdata/postgres_consumer_test.go](conformance/testdata/postgres_consumer_test.go).
Copy it into a separate Go module with the GoPi release and pgx/v5 stdlib
dependency, set GOPI_POSTGRES_TEST_URL to a disposable database, and run
go test -race. Do not use an existing application database.
