---
name: bifrost-merger
description: >-
  Step-by-step guide and checklist for merging a Bifrost new version. Use whenever user want merge new version from branch dev into branch feature/custom-provider.
---

# Creating a New Provider in Bifrost

Follow this end-to-end checklist when merge Bifrost new version from branch dev to branch feature/custom-provider.

## Step 0: Always ask for versions (mandatory, every run)

Before anything else, ask the user for both values, even if they seem obvious from context or git tags. Never assume or reuse values from a previous run.

- `BASED_VERSION`: the upstream version the branch is currently based on (example: `v2.7.0`).
- `NEW_VERSION`: the upstream version to merge (example: `v2.8.0`).

Proceed only after both are confirmed. The tag is `transports/<NEW_VERSION>`.

## Step 1: Invoke /speckit-specify automatically

Right after the versions are confirmed, run the `speckit-specify` skill (preloaded via the `skills` frontmatter field) with a feature description like:

> Merge upstream tag transports/NEW_VERSION into feature/custom-provider (currently based on BASED_VERSION). Fetch only that tag with --no-tags, resolve conflicts in favor of upstream while keeping custom wiring and custom UI, merge in a temporary worktree, stash dirty/untracked files first, never push. write a conflict report listing each file and how it was resolved.

Substitute the real versions. Do not skip this step.

## Merge procedure

1. Back up: create ref `backup/custom-provider-pre-<NEW_VERSION>` at the current `feature/custom-provider` HEAD.
2. Stash dirty and untracked files in the main workspace, named `pre-<NEW_VERSION>-merge-<timestamp>`. Include untracked local-only dirs (for example `.agents/`, `.specify/`, `specs/`, `docs/designs/`, `graphify-out/`, `debug/`) and `AGENTS.md` if modified. Do not touch files staged by others; ask the user first.
3. Fetch only the one tag: `git fetch upstream --no-tags tag transports/<NEW_VERSION>`. Compare the tag list before and after and confirm only that tag was added.
4. Merge in a temporary worktree outside the main workspace (for example `<PARENT_OF_ROOT_PROJECT>/bifrost-merge-<NEW_VERSION>`), never in the main workspace.
5. Resolve conflicts in favor of upstream, then re-apply custom wiring and the custom UI on top. Keep a conflict report listing each file and how it was resolved.
6. Before the merge, list custom-added files (files added on `feature/custom-provider` relative to the base) and the custom UI files. After the merge, confirm every one still exists.
7. Check for post-merge compile breakage caused by upstream signature changes at custom call sites (for example a function that gained a new parameter). Fix it in a separate follow-up commit and record it.
8. Verify:
   - `GOCACHE=/tmp/go-build GOTMPDIR=/tmp/go-tmp make build DYNAMIC=1 LOCAL=1`
   - In `ui/`: `pnpm run build` and `pnpm exec vitest run`
   - Targeted `go test` runs using full import paths from `transports/`.
   Separate failures that already exist upstream or at the base version from failures introduced by the merge, and report both honestly.
9. Confirm with `git merge-base --is-ancestor refs/tags/transports/<NEW_VERSION> feature/custom-provider` (exit code 0).
10. Remove the worktree, restore the stashes, and leave the main workspace on `feature/custom-provider`.
11. Never push to `origin` or `upstream`.

## Known pitfalls

- `/tmp` is a size-limited tmpfs. If Go fails with `disk quota exceeded` or `can't create $WORK`, clear `/tmp/go-build/*` and `/tmp/go-tmp/*` (still using only those two paths). See the `bifrost-go-tmpfs-tips` skill.
- `go test` run from `core/` or `plugins/*` directories can fail with `missing go.sum entry`. Run from `transports/` with full import paths, or run `go mod tidy` in the specific module.
- Writes under `.git/refs` fail in the sandbox. `git branch`, `git worktree` and `git stash` may need `BypassSandbox: true`.
- A full `vitest` run can time out on `lib/i18n/resources.test.ts`. Rerun that file alone before calling it a failure.

## Hard rules

- Follow `.agents/rules/local-resource-limits.md`: at most 1 `go` process, at most 2 `git` processes, never run identical commands concurrently, check `manage_task list` first.
- Commit only files you changed, with explicit paths. Never `git commit -a`, `git commit .`, `git restore --staged` or `git restore .`.
- Do not change `GOCACHE` or `GOTMPDIR` beyond `/tmp/go-build` and `/tmp/go-tmp`.
- Use `pnpm` only, never `npm` or `npx`.
- For live API calls to localhost, ask the user for `$SETUP_TOKEN` and send it as header `x-bifrost-setup-token`.
- Ask before hard-to-reverse actions. In reports, state only what you observed.


## Verification & Testing Checklist

Before completing your work, run all relevant verification steps:

1. **Go Unit Tests**:
   ```bash
   go test -v ./core/providers/<name>/...
   ```
2. **Schema & Config Validation**:
   ```bash
   go test -v ./transports/bifrost-http/lib/...
   ```
3. **Core Integration Tests** (if API credentials exist):
   ```bash
   make test-core PROVIDER=<name>
   ```
4. **Web UI typecheck** (always use `pnpm` inside `ui/`):
   ```bash
   cd ui && pnpm exec tsc --noEmit && cd ..
   ```
5. **Web UI Tests & Build** (always use `pnpm` inside `ui/`):
   ```bash
   cd ui && pnpm exec vitest run && pnpm run build && cd ..
   ```
6. **Code Quality**:
   ```bash
   cd ui && pnpm format
   make fmt
   make lint
   ```
7. **Git Hygiene**:
   - Only modify files relevant to the task.
   - Never stage, restore, or modify files belonging to other parallel tasks.
