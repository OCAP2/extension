# Maintainer context

Trace a change from the ArmA entry point through [dispatch](../internal/dispatcher), [parsing](../internal/parser), and the storage consumer before editing. For changes to a contract or failure path, record the triggering input, caller, expected outcome, durable effects, and the test that observes them. Use [local cases](testkit.md) for synthetic checks.

| Boundary | Invariants to trace |
| --- | --- |
| Native commands | Keep the C exports in [the native interface](../pkg/a3interface) and positional arguments used by existing SQF scripts. Preserve callback shape and command queue ordering. |
| Mission save and export | Follow [mission save](../cmd/ocap_recorder/mission_save.go) to [memory storage](../internal/storage/memory) and the [v1 writer](../internal/storage/memory/export/v1/stream.go). Check that plain JSON and gzip decode to the same recording and preserve optional fields and player identities. |
| WebSocket delivery | Follow [connection and replay](../internal/storage/websocket) and [wire types](../pkg/streaming/messages.go). Verify the older start and end acknowledgements, reconnect replay, and the receiving web server's storage contract. |
| Persistent storage | Follow [database setup](../internal/database), [GORM models](../internal/model), and the [SQLite](../internal/storage/sqlite) and [PostgreSQL](../internal/storage/postgres) backends. Verify old rows and schemas, queue retries, and artifact readability after writes. |

Use owning-file history and the actual consumer to recover why a rule exists. Record unresolved deployment or provider checks with the affected boundary. Review consequential changes with the [contract or recovery roles](agent-workflows.md).
