---
name: bifrost-go-tmpfs-tips
description: Use when running Go builds or tests in the bifrost repo and they fail with "disk quota exceeded", "can't create $WORK", or "missing go.sum entry"; also when git ref writes fail in the sandbox.
---

# Bifrost Go on tmpfs: troubleshooting

## Disk quota exceeded on /tmp
`GOCACHE=/tmp/go-build` and `GOTMPDIR=/tmp/go-tmp` live on a 7.8G tmpfs. A full build plus tests can fill it.
1. Check with `df -h /tmp`.
2. If usage is above about 60%, run `rm -rf /tmp/go-build/* /tmp/go-tmp/*` while no Go process is running, then rerun the test.
3. Do not change the `GOCACHE` or `GOTMPDIR` values. Only empty the directories.
4. After a quota failure, treat the test results as invalid and rerun them.

## missing go.sum entry when testing core or plugins
Run the test from the `transports/` module instead of from the package's own directory:
`cd transports && go test github.com/maximhq/bifrost/core/providers/anthropic`

## Sandbox blocks writes under .git/refs
`git branch`, `git worktree add`, and `git stash` can fail inside the sandbox. Rerun only that one git command with `BypassSandbox: true`.
