# v0.3.0 durable conversation increment

The previous release's root checkpoint contract remains available. The
standalone SQL mode adds an ordered input inbox, atomic checkpoint-derived
conversation history and task/next-request commit. Failed or cancelled turns
pause a conversation. Blocked tasks retain the active slot until reconciled.
Generic tasks cannot allocate the reserved conversation/child identity
namespaces. The host still authorizes admission and resource use.

The new subagent controller creates idempotent child tasks with a parent
lease and explicit host policy. Child wait is a settled-boundary primitive,
not an automatic tool suspension. Worker.Serve implements a bounded
in-process polling pool; it is not a Temporal adapter.

Parallel tools are opt-in, all-read batches with a caller-supplied
independence/classification policy. Mixed batches retain serial order.
Per-operation claims/receipts and reconciliation remain the authority.

## Scope

See the current README and issue #1 for the remaining gates. This release
does not declare TS Pi parity, real-model long-context quality, public PXB
compatibility, cross-platform runtime acceptance, or Hobby deployment.

## Executed evidence (2026-12-11)

- Go 1.27.0 on Linux: full repository tests passed in 96 packages
  with tests; four packages had no test files. All 11 public packages
  passed the race detector. CGO-disabled SDK/example build and offline
  echo task example passed.
- PostgreSQL 16 disposable integration: two independent connection pools,
  task fencing and uncertain receipt reconciliation, six queued conversation
  inputs with concurrent admission and ordered context/result commit. Both
  external-consumer tests passed with the race detector (pre-release local
  module replacement).
- Actual subprocess exit after a committed final model checkpoint and
  before task completion: resumed using SQLite and a replacement worker;
  zero additional model requests and one committed conversation result.
- Opt-in SQLite long-run: 1,000/1,000 turns, exactly 1,000 loopback fixture
  calls and 2,000 committed messages, preserving initial history and the
  stable conversation identity. 74.85 seconds wall-clock in this run.
  This uses deterministic synthetic responses, not a paid or real model,
  and does not establish recall quality, compaction or cross-language speed.
- Read-only tool concurrency overlapped real goroutines, returned receipts
  in intent order and replayed without re-dispatch; mixed classification
  stayed serial. Host-authorized fenced child spawn and the bounded worker
  pool passed their tests.
- CI remains manually dispatched; no automatic workflow or release job
  was triggered by these changes.

Reproduce the opt-in long conversation with:
```sh
GOPI_LONG_CONVERSATION_TURNS=1000 go test -count=1 -timeout=8m ./conversation -run '^TestLongConversation$' -v
```
