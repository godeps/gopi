# GoPi v1.0.0 — stable SDK acceptance

Baseline: released v1.0.0-rc.2, main 81d460c. The original broad upstream
parity roadmap stays open. The stable SDK release contract is
[v1 compatibility](v1-compatibility.md), not full TypeScript or legacy TUI
compatibility.

## New implementation

- Offline settled selected-branch JSONL to SQL migration with immutable
  provenance, original transcript, compacted context and explicit new
  binding/grants. Idempotent import; refuse unresolved/incomplete history;
  source untouched. Native CLI import and continued conversation test.
- Transactional schema setup and PostgreSQL advisory serialization.
- ChargeAudit distinguishes unknown model attempts, missing charge receipts
  and recorded external charge amounts. No inference of actual invoices.
- Stable Version and CheckpointProtocol, native CLI version command.
- Actual RC2 module created an unfinished checkpoint in SQLite; candidate
  reopened and recovered it with no provider redispatch. See the independent
  conformance/testdata/upgrade writer/reader.
- Eleven normalized actual upstream Pi v1.9.1 cases now include the
  settled-batch steering boundary; GoPi receipt replay is also verified.

## Executed acceptance (2026-12-11)

- Migration, billing audit, CLI continuation and durable tests under Race.
- PostgreSQL 16 independent consumer: four tests passed, including concurrent
  fresh-schema setup, cross-pool import idempotency and genuine process
  crash after external effect, receipt reconciliation and cancel barrier.
- Thirty real configured-model turns, two summary calls, two SQLite reopens,
  four of four exact facts including corrections, and 60 original messages
  retained. Duration 31.54 seconds. Initial run stopped at the second
  compaction with 512 summary tokens; original reason was not recorded.
  A fresh independent test used a 2,048-token summary budget and passed.
  There was no automatic repeat of an uncertain logical operation.
- Prior RC2 native CI 4/4, real Hobby WKProto 12/12 and prior RC1 1,000
  synthetic turns remain separately identified baseline evidence.

## Remaining broader acceptance

No complete TypeScript upstream suite, automatic migration of the legacy
TUI's live persistence, full UI/package installer parity, actual provider
invoice completeness or unbounded real-model quality is claimed. These
remain open under #1, not silently reclassified as passed. The new native
SQL CLI and import are the supported v1 migration path. Actual provider
invoice data must be independently supplied/verified by the host.


## Final release verification

- PR #10 merged at 85185e5434d14a543654e1e8af80a1ba1e7aaf58.
  The tested branch code commit 45714698b711f805e237c94003b0303b92164e40
  has the identical tree. Manual CI 48748757459 passed all four jobs:
  Linux full suite/Race/CGO-disabled build/example, native macOS,
  native Windows, and upstream Pi/QuickJS.
- The initial local full suite encountered public checksum service
  timeouts during generated extension module builds. The fixture now
  seeds the committed go.sum without disabling verification. The
  extension/agent targeted rerun passed. A subsequent full local
  execution request was blocked by the execution tool; the final
  exact-code remote full suite and all other CI jobs passed.
- GitHub Release and annotated v1.0.0 tag published. An independent
  module downloaded v1.0.0 (no local replace) with module checksum
  h1:MQmCDmou80GMYmDlxihjNQZs0hN+k0IKFIbfMP8nqqY=.
  A database created with the published rc.2 module recovered its
  checkpoint and original history with the published v1 module;
  zero additional provider requests.
- Hobby's existing deployment remains on the validated rc.2 module.
  No v1 application redeployment is asserted in this release.
