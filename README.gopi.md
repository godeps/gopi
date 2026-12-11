# GoPi — embeddable Go agent harness

Derived from Phi v0.30.5 (upstream commit 37e5ffcb6ac5e49a432b7c3dd3b99836fab76247).
The original MIT license, history, CLI, and provider implementations are retained.

Import `github.com/godeps/gopi`. `New(Config)` configures an isolated model client;
`Runner.Run(ctx, Request, Checkpoints)` runs or replays an ordered agent turn.
A checkpoint owner must atomically save model output and ordered tool intents,
fence concurrent writers, and reconcile external effects with idempotent receipts.
GoPi makes no implicit shell, filesystem, MCP, plugin, or network calls except
the configured model endpoint. The host supplies the current authorized tool schema.
No automatic retry of ambiguous durable model POSTs; no automatic redirect.
The host owns tenancy, permissions, budgets, session memory and durable orchestration.
The original Phi CLI is not the embeddable SDK and does not provide the same
host-controlled durability semantics.

The first integration target is Hobby. Hobby's existing SQL checkpoints and Temporal
workflow remain the source of truth; unfinished turns must not be replayed with
a different checkpoint format. Standalone SQL checkpoints are available in `durable` (SQLite and PostgreSQL dialect).
Independent child agent scheduling and Temporal adapters remain host-owned.

## Standalone checkpoint example

```go
store, db, err := durable.OpenSQLite(ctx, "agent.db")
if err != nil { return err }
defer db.Close()
run, err := store.Open(ctx, runID, durable.Options{
    Binding: modelAccountAndInputDigest,
    Execute: authorizedExecutor,
    ReconcileTool: reconcileExistingReceipt,
    ReconcileModel: reconcileExistingModelReceipt,
})
if err != nil { return err }
answer, err := runner.Run(ctx, request, run)
```

A restart must use the same run ID and binding. A claimed but unrecorded external
outcome is deliberately blocked until the supplied reconciler provides a receipt.
The SQLite helper uses a single connection; a shared PostgreSQL deployment may
provide a database/sql connection to `durable.New(ctx, db, "postgres")`.
The SQL store persists parent-run links and step-bound steering; the caller owns
scheduling, durable child lifecycle and tenancy. No hidden automatic permission
escalation or replay of external writes. PostgreSQL dialect is implemented but
must be validated against a real database before production adoption.
