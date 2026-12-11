# Pinned TypeScript Pi comparison

Upstream v1.9.1, commit 85d8aa1104042064da11f68c1f77cbd931dbb769.
The npm lock file pins the upstream distributions and dependencies.

run.mjs executes upstream agentLoop; durable.mjs executes upstream Harness
using SQLite. Go conformance tests use the same logical scenarios.
The optional sandbox/quickjs.mjs is a host-managed JSONL compatibility
adapter using the actual upstream QuickJS/WASM package. No model-controlled
executable, environment or filesystem is exposed. The host must provide and
own the isolated connection. The Go SDK never starts the helper implicitly.

See ../../docs/sdk-v1-rc1-acceptance.md for commands and evidence.

steering.mjs compares the actual upstream settled-batch steering boundary;
set GOPI_PI_STEERING_TRACE to its JSON output for Go comparison.
