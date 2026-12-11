# GoPi v0.4.0 acceptance — 2026-12-11

This release advances issue #1. It is not a v1.0.0 parity declaration.

## Implemented and exercised

- SQL context changes use the idle conversation digest and immutable change
  IDs; stale revisions are rejected. The full original committed history
  survives compaction and model binding/version switching.
- Model-facing child spawn and receipt commit together. Pending waits yield
  the parent lease, and completed children wake it. Host authorization and
  separately resolved child grants are mandatory.
- Public MCP stdio and PXB tool adapters use caller-provisioned streams.
  Existing PXB author SDK now lives in the root Go module. Legacy extension
  protocol and CLI regressions remain in the full suite.
- Temporal scheduling claims exact SQL task IDs. A real disposable
  Temporal 1.28.2 service with PostgreSQL 16 backend executed a parent and
  child workflow against a SQLite GoPi store. Parent made exactly three
  fixture model requests; child made one; one child was persisted; both
  finished successfully.
- Standalone CLI/RPC is a public-SDK consumer with an empty default roster.
  Duplicate immutable task run returns the existing receipt.
- Bounded Code Mode composes allowed tools through stable checkpoint
  identities and receipt references. Replay does not re-dispatch.
- Usage receipts are keyed by committed model steps. Cost estimates use
  explicit prices; OTel hooks do not emit prompts, arguments or credentials.

## Executed checks

| Check | Result |
| --- | --- |
| Linux Go 1.27, full go test ./... | 104 test-bearing packages passed |
| Race checks | 16 packages passed |
| CGO-disabled core/CLI/example build | passed |
| Standalone SDK example | succeeded; 2 model steps, 1 tool step |
| Disposable PostgreSQL 16 independent consumer | both cross-pool tests passed, including context CAS and original history |
| Temporal SDK workflow tests | passed |
| Real disposable Temporal parent/child test | passed (1.41 s test time) |
| Earlier v0.3.0 synthetic 1,000-turn continuity | prior release evidence; not reclassified as a v0.4 live-model run |

Initial full run hit the existing 100 ms test lease before opening the
checkpoint under load. The test now injects expiry after the ambiguous tool
receipt has been established, retaining the stale-owner/reconciliation
assertions. A fresh complete run passed. The disposable Temporal setup first
ran out of new Docker network address pools; its own two containers were
then attached using the default bridge and an explicit link. The live test
waits for namespace registration, not just a successful gRPC connection.
Test containers are removed; no production service was changed.

## Reproduction

    go test -count=1 -timeout=5m ./...
    go test -race ./ ./ai ./agent ./durable ./task ./session ./conversation ./subagent ./tools ./skills ./mcp ./extension ./codemode ./telemetry ./scheduler/temporal ./cmd/gopi
    CGO_ENABLED=0 go build ./ ./examples/sdk ./cmd/gopi
    go run ./examples/sdk

The independent PostgreSQL test under conformance/testdata requires a
disposable DSN, and the live Temporal test requires an explicitly provided
disposable server via GOPI_TEMPORAL_TEST_ADDRESS. Normal tests never require
paid model access. The manual-only CI now includes native macOS and Windows
public SDK jobs; those jobs have not been executed here.

## Remaining release gates

No full cross-language comparison to the pinned TypeScript reference has
been executed. No arbitrary-code compatibility, full legacy CLI/PXB
model/UI unification, cross-platform native run, provider-billing equality,
comprehensive distributed chaos acceptance or Hobby production upgrade is
claimed. See the roadmap and issue #1.
