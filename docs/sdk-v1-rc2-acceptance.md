# GoPi v1.0.0-rc.2 acceptance — 2026-12-11

The candidate preserves the public checkpoint wire shape and existing
Hobby host ownership contract. The shared turnloop controls model/tool
round ordering for both the public Runner and legacy local TUI. The TUI
continues using its own JSONL storage, compaction policy and rendering.

## Executed evidence

- Four real HTTP protocol fixtures, missing/truncated/complete responses,
  plus the last-chunk Chat Completions regression: 13 cases pass under Race.
- Existing public Runner, legacy engine and CLI regression pass. The
  shared coordinator's budget/cancellation tests pass under Race.
- PXB authorized intercept proposal, deny-only gate, rejection of rewritten
  immutable args and buffered UI notification tests pass under Race.
  Acknowledged extension errors are distinct from transport errors.
- Actual pinned TypeScript Pi v1.9.1: nine core normalized cases plus one
  durable SQLite close/reopen case pass. Added unknown tool, invalid args,
  policy block and confirmed tool failure. Error strings intentionally
  normalize to one error outcome; no equivalence of untrusted rewrite
  behavior is claimed.
- Disposable PostgreSQL 16 independent consumer: all three tests pass
  under Race. The new process fault test terminates a worker immediately
  after an external operation-ID write, before checkpoint receipt commit.
  A new pool requests cancellation, obtains the expired lease, refuses
  terminal cancellation while the receipt is unknown, reconciles the write
  and stops before a new model step. Exactly one external write exists.
- Opt-in real configured model: five synthetic chat turns and one summary
  generation completed; summary replay did not call the model again.
  After SQLite close/reopen both early fictional facts were recalled
  correctly, and all ten original messages remained. Test duration 8.78 s.
  No production data or provider credential is present in the report.
- Complete Linux go test ./... passed for 106 test-bearing packages
  (the new turnloop package's separate test was added after that run and
  passed); 27 Race packages passed, including the actual QuickJS adapter
  and expanded TS comparison. CGO-disabled build and SDK example passed.

## Reproduction

Use normal go test ./... and the manual CI workflow. The PostgreSQL
external-consumer fixture must use a disposable DSN. The live model
test is opt-in: GOPI_LIVE_MODEL_URL, GOPI_LIVE_MODEL and a credential
file GOPI_LIVE_MODEL_KEY_FILE (or explicit GOPI_LIVE_MODEL_KEYLESS=1).
It uses only synthetic prompts and six intended model requests. Never
point it at an unapproved endpoint. Provider billing records are not
available from the quality test; the external receipt store is not a
provider invoice API.

The full upstream suite, legacy TUI SQL persistence migration, actual
provider charge/invoice matching, and broader model quality are not
claimed complete.

## Final CI and Hobby integration evidence

- Manual CI run [48730971433](https://github.com/godeps/gopi/actions/runs/48730971433): all four jobs succeeded on candidate code c339faf, including native Linux/macOS/Windows and actual upstream Pi comparisons. The released rc.2 code is merged at ae8a8b4 (PR #8).
- A downstream host verified the published module with PostgreSQL and integration tests.
- Downstream deployment passed health and readiness checks.
- Post-deployment checks verified delivery, reconnect and deduplication.

This closes the scoped Hobby deployment and live-chat gate for rc.2. It does not close the full upstream test-suite, legacy TUI SQL migration/full extension compatibility, actual provider invoice verification or broader live-model quality gates. The release remains v1.0.0-rc.2; no stable v1.0.0 tag has been asserted.
