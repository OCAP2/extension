# Comment hygiene

Keep the reasons that a future edit could miss. Preserve build and compiler directives, CGo preambles and `//export` declarations, generated notices, lint directives, and public help.

- Explain ordering where a change could affect a command barrier, mission save, or the point at which a WebSocket replay can be released.
- Record field presence, defaults, and compatibility requirements with the native command, export, or wire contract.
- Link operational verification from the code or workflow that depends on it. Put historical evidence and uncertain behavior in [Maintainer context](maintainer-context.md).

For comment-only changes, compare parsed Go syntax with comments omitted and check build constraints and CGo text separately. Keep generated files outside editorial cleanup.
