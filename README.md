# agent-factory

Autonomous multi-agent software engineering orchestrator built around `agy` and `grok` with Git worktree isolation, hard quota governance, cross-lab adversarial auditing, real Chromium browser proof capture (`.mp4` video + keyframe `.png`s), and an embedded Kanban Web Board + CLI.

## Quick Start

```sh
make install
factory doctor
factory serve --port 4310
```

`make install` installs both `~/.local/bin/factory` and the bundled `agent-factory` agent skill (`~/.agents/skills/agent-factory`), allowing any AI agent (`agy`, `grok`, etc.) to control the orchestrator in natural language.

Add a task:

```sh
factory add "Add dark mode toggle with persistent state" --repo ~/allprojects/my-app --type web
```

Inspect & approve in the Web Board at `http://localhost:4310` or via CLI:

```sh
factory status
factory inspect <task-id>
factory approve <task-id>
```

See [AGENTS.md](./AGENTS.md) and [docs/ROADMAP.md](./docs/ROADMAP.md) for architecture details.
