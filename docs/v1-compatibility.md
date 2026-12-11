# GoPi v1 compatibility contract

GoPi v1.0.0 is the stable, native Go SDK release. Its API is independent of
TypeScript Pi. Stability is not a claim of universal upstream parity.

## Supported surface

The root Runner/Checkpoints/Request/ModelStep contracts and public SDK
packages documented in README are supported in v1.x, including the
explicit optional Temporal, extension, workspace and sandbox adapters.
The in-module Go PXB author SDK and the public CLI/RPC documented commands
are supported; the legacy Phi TUI and internal packages are not stable
library APIs. New features may be additive. Breaking changes to the
stable API or checkpoint protocol require a new major version or an
explicit opt-in protocol revision. The Go module path remains unchanged.

Version and CheckpointProtocol are exported constants. Execution bindings
and task versions are host-owned and must remain pinned for replay.
An SDK patch/minor version does not change a host's run identity.

## Persistence

Upgrade only from an independently backed up, compatible store.
Install schema changes transactionally. PostgreSQL serializes installation
with a transaction-scoped advisory lock. The current schema change is
additive; the existing model/tool checkpoint JSON and stable operation
IDs remain unchanged. No automated reverse downgrade is promised.
The released RC2 writer/current v1 reader upgrade fixture verifies an
unfinished checkpoint after a database reopen without re-dispatch.

A legacy JSONL transcript is a local resource, not a transactional effect
ledger. An explicit offline import of a settled selected branch is
supported. The importer never recovers an uncertain legacy effect by
pretending that transcript text is an authoritative receipt. The old
writer must be stopped and the host must reconcile its effects first.
Legacy TUI still uses its original local storage unless the user chooses
the native SQL CLI or an SDK consumer. Legacy plugin installer/TUI parity
is not an ABI promise.

## Reliability and authorization

Model response completion and immutable ordered tool intents precede
external dispatch. Unknown outcomes require evidence, never blind retry.
SQL leases and fencing prevent stale owners from committing new steps;
they cannot retract an already sent external effect. Reconciliation is
host-controlled. A cancel is a barrier, not a promise that an in-flight
external action was reversed.

All grants, tenancy, credentials, resource roots and network endpoints
are host-owned. The SDK never grants ambient privileges. PXB interception
may propose changes, but cannot rewrite committed effects. Optional
QuickJS runs through a host-provisioned carrier and replays tool receipts,
not arbitrary VM state. Legacy extension installation is not implicit.

## Evidence versus scope

The documented release tests exercise all supported public modules,
native platforms, SQL and real configured-model fixtures, not every
possible provider deployment or TypeScript upstream test. Provider cost
estimates, observed usage and host-verified billing receipts are different
quantities; AuditCharges reports gaps, not invoice completeness. No
actual invoice has been obtained for this release. Real-provider 30-turn
recall is a bounded quality sample, not a guarantee about all models.
Full upstream compatibility and expanded quality/invoice acceptance
remain tracked in issue #1. This contract makes the independently usable
Go SDK stable without closing that broader work.
