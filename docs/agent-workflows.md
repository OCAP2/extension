# Agent roles and handoffs

Delegate when separate context or independent work improves the result. Assign each agent one bounded question and give it the applicable brief.

| Role | Scope | Return |
| --- | --- | --- |
| [Explorer](../.agents/agents/explorer.md) | Read-only contract or history trace | Entry points, consumers, durable effects, and evidence gaps |
| [Worker](../.agents/agents/worker.md) | Named files for an agreed change | Changed files, checks, and integration needs |
| [Contract reviewer](../.agents/agents/contract-reviewer.md) | Read-only review of caller and format compatibility | Concrete consequences with source links |
| [Recovery reviewer](../.agents/agents/recovery-reviewer.md) | Read-only review of retries, ordering, and cleanup | Trigger, failure sequence, and durable outcome |

Include the pinned revision and any working-tree diff, scope, compatibility constraints, checks, and a stopping point. Assign workers disjoint files. The coordinator checks the findings against source and owns final integration and verification.

## Go source navigation

Use `rg` for entry points and `go list` and `go doc` for build context and API evidence. When available, use `gopls definition`, `gopls references`, and `gopls check` with the target platform and CGO settings. Follow the producer and consumer separately when a format crosses repositories. Read the [local cases](testkit.md) before introducing a new harness.

## Discovery

Keep shared instructions in [AGENTS.md](../AGENTS.md) and briefs and skills in [`.agents/`](../.agents). Claude Code imports the shared guide through [CLAUDE.md](../CLAUDE.md). Validate relative links, skill frontmatter, and `git diff --check` when editing the guidance.
