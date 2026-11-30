# Local test cases

Run from the repository root with the toolchain in [go.mod](../go.mod). Cases use synthetic mission data, temporary storage, and loopback where practical.

| Case | Command |
| --- | --- |
| Native command dispatch | `go test ./pkg/a3interface ./internal/parser ./internal/dispatcher ./internal/worker` |
| v1 export | `go test ./internal/storage/memory/...` |
| WebSocket delivery and recovery | `go test -race ./internal/storage/websocket` |
| Mission save and upload | `go test ./cmd/ocap_recorder ./internal/api` |
| Database storage | `go test ./internal/database ./internal/storage/sqlite ./internal/storage/postgres ./internal/model/...` |

Use `-run` and `-count=1` for a named regression. Loopback recovery checks exercise the producer, while the real game process, a deployed server, and an external PostgreSQL instance require separate acceptance. For whole-suite coverage and native builds, see [Contributing](../CONTRIBUTING.md).
