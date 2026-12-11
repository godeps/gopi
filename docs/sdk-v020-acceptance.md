# v0.2 SDK foundation

This increment exposes six previously internal capability groups, adds the
task worker and SQL lifecycle, and keeps the v0.1 root checkpoint integration.
The legacy Phi CLI remains supported by its previous engine until a later
migration. The independent consumer acceptance fixture compiles public
entrypoints and verifies real PostgreSQL cross-pool claim/lease fencing,
signal delivery, child wake and uncertain tool receipt recovery.

Acceptance is scoped to this increment. Cross-language TS Pi conformance,
full PXB/CLI consolidation, server-side Temporal adapter, durable conversation
inbox, tool parallelism, automatic scheduler service, long-run and Windows/macOS
runtime tests remain separate gates. Hobby production data is not migrated
by these tests.

## Executed evidence (2026-12-11)

- Go 1.27.0 on Linux: go test ./... passed for 94 packages with tests;
  four packages report no test files, including the example.
- Race detector passed for all nine public packages (root, ai, agent, durable,
  task, session, tools, skills, mcp).
- The independent consumer fixture passed under the race detector against a
  disposable PostgreSQL 16 database, with two distinct connection pools.
  It used a local module replacement for pre-release source validation.
- The SQLite offline SDK example completed a task with two model steps and
  one authorized echo tool, yielding the expected final result.
- The original Session JSON wire representation and existing ordered
  checkpoint request contract are retained. Phi extension fixture generation
  no longer attempts VCS stamping of temporary source modules.
