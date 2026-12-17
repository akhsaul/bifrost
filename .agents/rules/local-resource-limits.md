# Local resource limits

The local machine has limited compute. Follow these limits in every task.

- Run at most 1 `go` process at a time (`go build`, `go test`, `go vet`, `make build`, `make test-*`). Run Go commands one after another, never in parallel.
- Run at most 2 `git` processes at a time.
- Never start a command that is identical to one already running. Before launching a long command, run `manage_task list`. If the same command is running, wait for it. Do not relaunch it.
- When a background command is slow, check its status and wait. Do not start a copy.
