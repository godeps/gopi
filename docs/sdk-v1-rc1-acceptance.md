# GoPi v1.0.0-rc.1 candidate acceptance — 2026-12-11

This is a release candidate, not an assertion that every v1.0 gate or
TypeScript Pi behavior has been verified.

## Executed locally

- Go 1.27 on Linux: 106 test-bearing packages passed the complete suite.
  18 selected public/CLI/conformance packages passed the race detector.
  CGO-disabled core/CLI/example build and offline SDK example passed.
- PXB model stream, explicit authorization denial, command proposal and
  durable worker completion/replay passed.
- Interactive CLI persisted history across two invocations. Workspace
  read/list/write/edit enforce explicit root, reserved path exclusions,
  regular files, expected SHA-256, bounded data and receipt reconciliation.
- Cancellation requested during an active model call prevents a later
  tool dispatch. A terminal cancel cannot conceal unresolved effects.
- Summary request and model binding commit before generation; unknown
  outcomes require explicit reconciliation. A repeated change ID reused
  the saved summary without another model call. Original history survived.
- Host-supplied billing evidence for an unknown model call was accepted
  once; conflicting duplicate evidence was rejected. This uses a fixture,
  not a real invoice.
- Actual upstream npm packages @earendil-works/pi-agent-core, pi-ai,
  pi-schema, pi-durable and pi-codemode at 1.9.1; upstream tag resolves to
  commit 85d8aa1104042064da11f68c1f77cbd931dbb769.
  Five core cases matched normalized call counts, tool sets, receipt order,
  concurrency and final answer. A sixth actual SQLite durable case matched
  busy submission queuing, close/reopen identity and ordered history.
- QuickJS/WASM executed an actual JavaScript script twice, with two total
  tool dispatches; process, fetch and require were absent from the script.
  Go-only script tests rejected divergent replay and exercised JSONL.
- The earlier v0.4 PostgreSQL and live Temporal results remain previous
  release evidence unless repeated for this candidate.

## Reproduce pinned upstream comparison

    cd conformance/pi
    npm ci --ignore-scripts --no-audit --no-fund
    node run.mjs > /tmp/pi-core.json
    node durable.mjs > /tmp/pi-durable.json
    cd ../..
    GOPI_PI_UPSTREAM_TRACE=/tmp/pi-core.json GOPI_PI_DURABLE_TRACE=/tmp/pi-durable.json go test -count=1 -v ./conformance
    GOPI_QUICKJS_ADAPTER="$PWD/conformance/pi/sandbox/quickjs.mjs" go test -count=1 -run '^TestLiveQuickJSReplay$' -timeout=90s -v ./codemode

The model responses are deterministic fixtures. Timing compares a Go SQL
durable runtime against the TS in-memory core and is not a fair speed
ranking. Neither live commercial model quality nor complete upstream
parity follows from six common cases.

## Release gate status

The manual-only workflow includes Linux, native Windows/macOS public SDK
checks and pinned TS/QuickJS. Local evidence is not a substitute for
completed hosted platform jobs. The legacy interactive TUI and full
extension interception/UI integration, comprehensive TS reference cases,
commercial-provider recall/compaction quality, real invoice verification,
broader distributed fault injection and Hobby deployment remain separate
gates. The optional QuickJS adapter is not a mandatory Go runtime dependency.
