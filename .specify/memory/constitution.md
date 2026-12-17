<!--
Sync Impact Report
- Version change: (unratified template) → 1.0.0
- Modified principles:
  - [PRINCIPLE_1_NAME] → I. Package Manager & Runtime Discipline (pnpm-Only)
  - [PRINCIPLE_2_NAME] → II. Go Environment, Build Flags & /tmp/ Cache Hygiene
  - [PRINCIPLE_3_NAME] → III. Process Concurrency Limits
  - [PRINCIPLE_4_NAME] → IV. Live API Debugging Protocol
  - [PRINCIPLE_5_NAME] → V. Performance, Modularity & Request-Flow Discipline
- Added sections:
  - Toolchain & Workspace Constraints (from [SECTION_2_NAME])
  - Development Workflow & Git Hygiene (from [SECTION_3_NAME])
- Removed sections: None
- Follow-up TODOs: None
-->
# Bifrost AI Gateway Constitution

## Core Principles

### I. Package Manager & Runtime Discipline (pnpm-Only)

All JavaScript and TypeScript package management, dependency installation, script execution,
typechecking, testing, and UI builds MUST use `pnpm` exclusively. `npm`, `npx`, `yarn`, or
separate standalone Node.js, Bun, or Deno installers MUST NOT be invoked, because `pnpm`
already provides the managed Node.js, Bun, and Deno runtimes required by the repository.

Rationale: Enforcing a single package manager and runtime entry point prevents lockfile drift,
eliminates environment discrepancies across contributors, and aligns with the Makefile toolchain.

### II. Go Environment, Build Flags & /tmp/ Cache Hygiene

All Go compilation, test, and `make` commands MUST use `GOCACHE=/tmp/go-build` and
`GOTMPDIR=/tmp/go-tmp`. Directories outside `/tmp/` MUST NOT be used for Go build caches or
temporary Go artifacts. Every `make build` and `make dev` invocation MUST specify
`LOCAL=1 DYNAMIC=1` so the binary is dynamically linked against the local `go.work` workspace.
When `/tmp/` becomes full, Go cache directories inside `/tmp/` MAY be cleared; developers and
agents MUST account for slower initial Go execution immediately after cache deletion before
subsequent cached runs return to normal speed.

Rationale: Keeping Go caches on `/tmp/` avoids disk quota issues and speeds up iterative builds,
while `LOCAL=1 DYNAMIC=1` guarantees local workspace module resolution.

### III. Process Concurrency Limits

When executing commands or background tasks via `run_command` or task runners, Go-related
workloads MUST be limited to at most 1 concurrent process. Non-Go workloads, including `pnpm`
tasks, MUST be limited to at most 2 concurrent processes (for example, 2 `pnpm` processes, or
1 `pnpm vitest` process alongside 1 `pnpm typecheck` process).

Rationale: Bounding concurrency avoids CPU/RAM saturation, Go build-cache contention, and
`/tmp/` storage exhaustion during parallel agent or developer runs.

### IV. Live API Debugging Protocol

When investigating a bug that requires querying a running live Bifrost API instance on
`localhost`, the agent MUST ask the user which `localhost` port is active (typically `8080`)
and request the setup token before issuing requests. Every live API request MUST include the
`x-bifrost-setup-token: $token` HTTP header using the provided setup token.

Rationale: Asking for the active port and token prevents guesswork against unauthenticated or
non-standard local endpoints and preserves local security boundaries.

### V. Performance, Modularity & Request-Flow Discipline

Changes on the request path (handlers, plugins, providers, streaming, key selection, and auth)
MUST preserve Bifrost's low-latency architecture, per-provider queue isolation, and zero-overhead
common path, accompanied by `-benchmem` benchmarks and bounded retention accounting when state is
cached. Stream-sized buffers or growing per-request state MUST live in a `RequestID`-keyed
manager rather than `BifrostContext`, and streaming paths MUST use dedicated streaming HTTP
clients without whole-response read deadlines.

Rationale: Bifrost's core value proposition depends on ~11µs gateway overhead at high throughput
and strict fault isolation between providers.

## Toolchain & Workspace Constraints

- **Go Multi-Module Workspace**: `go.work` links `core/`, `framework/`, `transports/`, and
  `plugins/*/`. Dependency updates (`go mod tidy`) MUST be executed inside the specific module
  directory, never at the repository root.
- **UI Toolchain**: All frontend commands (`vitest`, `typecheck`, `lint`, `build`) MUST run via
  `pnpm` from `ui/`, respecting the maximum of 2 concurrent non-Go processes.
- **Temporary Storage Boundary**: Go `GOCACHE` and `GOTMPDIR` MUST remain strictly within
  `/tmp/` (`/tmp/go-build` and `/tmp/go-tmp`), with `/tmp/` Go cache cleanup serving as the
  approved recovery procedure when `/tmp/` capacity is exhausted.

## Development Workflow & Git Hygiene

- **Git Commit Exclusions**: Every `git commit` MUST exclude `specs/`, `.specify/`, and
  `graph-out/`. Spec Kit working directories and generated graph artifacts MUST NOT be included in
  repository commits.
- **Explicit File Staging**: Commits MUST target only the exact files modified for the task
  (`git commit <path1> <path2> ... -m "..."`). Blanket commits (`git commit -a` or
  `git commit .`) and modifying or unstaging files staged by parallel contributors are prohibited.
- **Verification Gates**: Go verification runs MUST execute sequentially (max 1 Go process at a
  time) with `LOCAL=1 DYNAMIC=1` for `make build` and `make dev`; JS/TS verification runs MUST
  use `pnpm` within the max 2 concurrent process limit.

## Governance

This Constitution supersedes ad-hoc practices across all Bifrost specifications, plans, tasks,
and agent executions. All pull requests, code reviews, and Spec Kit phases (`/speckit-plan`,
`/speckit-tasks`, `/speckit-analyze`, `/speckit-implement`) MUST verify compliance with every
Core Principle and workflow rule; any necessary exception MUST be explicitly documented and
justified in the corresponding implementation plan.

Amendments require updating `.specify/memory/constitution.md`, documenting a Sync Impact Report
for review, advancing `Version` according to semantic versioning (`MAJOR` for backward-incompatible
principle removals or redefinitions, `MINOR` for new principles or materially expanded guidance,
and `PATCH` for clarifications or non-semantic edits), and setting `Last Amended` to the
amendment date in ISO `YYYY-MM-DD` format. Use `AGENTS.md` for detailed runtime architecture
and module guidance alongside this Constitution.

**Version**: 1.0.0 | **Ratified**: 2026-12-07 | **Last Amended**: 2026-12-07
