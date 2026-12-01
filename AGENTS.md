# OCAP Recorder agent guide

Start with [Contributing](CONTRIBUTING.md). Use [Maintainer context](docs/maintainer-context.md) to trace a contract, failure path, or guard and [Comment hygiene](docs/comment-hygiene.md) for comment edits.

- Preserve the [ArmA entry points](pkg/a3interface), command names and argument positions, and blank and zero defaults used by existing callers. Follow a changed command through parsing, dispatch, and its storage consumers.
- Review [mission save](cmd/ocap_recorder/mission_save.go), [v1 export](internal/storage/memory/export/v1), and [WebSocket messages](pkg/streaming/messages.go) when changing mission data. Preserve field presence, frame numbering, reconnect behavior, and SQLite and PostgreSQL data written by earlier releases.
- Send streamed mission data to the web server for native v2 protobuf storage. By default the web server also keeps a v1 JSON copy and falls back to it when v2 writing fails; with `streaming.protobufOnly` it converts native v2 to v1 JSON on download. The memory backend's v1 JSON export and upload remain supported.
- Inspect the working tree before editing. Preserve local changes and use synthetic missions, paths, credentials, and loopback services. Use the [test cases](docs/testkit.md) without launching ArmA.
- Match [CI](.github/workflows) for Go tests, vet, and native builds. Check the coverage report for affected code and aim for 100% statement coverage. Keep deterministic success and failure tests close to the code they cover.

## Agent workflows

Use [roles and handoffs](docs/agent-workflows.md) for independent exploration, a disjoint implementation assignment, or a fresh review of a consequential change. The coordinator owns integration and final verification.

| Skill | Use when |
| --- | --- |
| [ocap-recorder-context-recovery](.agents/skills/ocap-recorder-context-recovery/SKILL.md) | Recover why a compatibility or recovery rule exists |
| [ocap-recorder-contract-review](.agents/skills/ocap-recorder-contract-review/SKILL.md) | Review native commands, storage, exports, or WebSocket delivery |
| [ocap-recorder-local-verification](.agents/skills/ocap-recorder-local-verification/SKILL.md) | Select platform, race, build, and coverage checks |
| [ocap-recorder-testkit](.agents/skills/ocap-recorder-testkit/SKILL.md) | Run named local compatibility and recovery cases |
