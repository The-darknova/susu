# Susu CLI Reference (`susu`)

Complete reference for all `susu` CLI subcommands, flags, timeout profiles, stage instruction customization, and shell autocompletion.

## Global Usage

```sh
susu <command> [flags] [arguments]
susu help
```

Default daemon URL across client commands: `http://127.0.0.1:4310`.
Default SQLite database path: `~/.local/share/susu/susu.db`.
Default stage routing config: `~/.config/susu/stages.yaml`.

---

## Commands

### `susu serve`
Start the orchestrator daemon, REST/SSE API, and embedded Web Control Board.

```sh
susu serve [flags]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--port` | `4310` | HTTP port for Web Control Board and API |
| `--db` | `~/.local/share/susu/susu.db` | SQLite database file path |
| `--concurrency` | `2` | Maximum concurrent worker cards |
| `--min-quota` | `20` | Minimum `agy` remaining quota percentage before fallback |
| `--config` | `~/.config/susu/stages.yaml` | Path to global `stages.yaml` |
| `--runner` | `<install-dir>/../runners/playwright-proof.ts` | Path to Playwright proof capture script |

---

### `susu service`
Manage the `systemd --user` background service (`~/.config/systemd/user/susu.service`).

```sh
susu service <install|uninstall|start|stop|restart|status|logs> [--port 4310]
```

| Action | Description |
| :--- | :--- |
| `install` | Write unit file, `systemctl --user daemon-reload`, and `enable --now` |
| `uninstall` | Disable/stop unit, remove unit file, and reload systemd |
| `start` / `stop` / `restart` | Control the running user service |
| `status` | Show `systemctl --user status susu` |
| `logs` | Tail the last 80 lines via `journalctl --user -u susu` |

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--port` | `4310` | Daemon HTTP port written into the systemd unit (`install` only) |

---

### `susu add`
Queue a new task card. Sends to the running daemon first, falling back to direct SQLite insertion if offline.

```sh
susu add "<goal>" --repo <path> [flags]
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--repo` | (required) | Target repository directory path |
| `--title` | auto-summarized | Optional short card title |
| `--issue` | `""` | Linked GitHub issue (`42`, `#42`, `owner/repo#42`, or URL); fetches title/body if goal is omitted |
| `--type` | `auto` | Project type: `auto`, `web`, `api`, `cli` |
| `--priority` | `3` | Priority `1` (lowest) through `5` (highest) |
| `--builder` | `agy` | Primary builder vendor (`agy`, `grok`, `claude`, `codex`, `pi`, `omp`, `opencode`, or custom vendor) |
| `--depends-on` | `""` | Comma-separated parent task IDs that must reach `MERGED` first |
| `--timeout-profile` | `standard` | Per-task timeout multiplier: `standard` (stage defaults), `extended` (2x), or `unlimited` (disables hard + idle timeouts) |
| `--server` | `http://127.0.0.1:4310` | Running daemon URL |
| `--db` | `~/.local/share/susu/susu.db` | Fallback SQLite path if daemon is offline |

Example:

```sh
susu add "Add persistent light/dark theme toggle" \
  --repo ~/allprojects/portly \
  --issue 42 \
  --type web \
  --timeout-profile extended

# Or pull goal & title directly from an issue:
susu add --repo ~/allprojects/portly --issue 42
```

When `--issue` is set (or an explicit issue URL / keyword reference such as `Fixes #42` appears in the title or goal), the orchestrator posts a structured claim comment on the issue before `PLANNING` starts, opens a structured PR with `Closes #42` (or `Refs #42` for decomposed subtasks), attaches a PR verification & evidence report comment (with inline secret-Gist screenshots if enabled), and posts the PR link back to the issue.

---

### `susu status`
Show live `agy` quota telemetry, active worker count, pause state, and all task statuses.

```sh
susu status [--server http://127.0.0.1:4310] [--db <path>]
```

---

### `susu inspect`
Print full task JSON, spec contract, stage run history (including token counts), and verified evidence manifest.

```sh
susu inspect <task-id> [--server http://127.0.0.1:4310] [--db <path>]
```

---

### `susu watch`
Stream live formatted agent console events (`[INIT]`, `[TOOL]`, `[OUT]`, `[ERR]`, `[DONE]`) over SSE, or print the latest offline `.jsonl` transcript when the daemon is not reachable.

```sh
susu watch [task-id] [--server http://127.0.0.1:4310]
```

---

### `susu attach`
Attach to the task's isolated Git worktree via `herdr-core` (`hc`) if available, or open an interactive `$SHELL` directly inside the worktree.

```sh
susu attach <task-id> [--server http://127.0.0.1:4310] [--db <path>]
```

---

### `susu approve`
Push the verified branch to `origin`, open a structured GitHub PR via `gh pr create`, post the verification & evidence report comment on the PR (with optional secret-Gist screenshots), comment back on any linked GitHub issue, remove the isolated worktree, and transition the card from `HUMAN_GATE` to `MERGED`.

```sh
susu approve <task-id> [--server http://127.0.0.1:4310]
```

---

### `susu reject`
Send a `HUMAN_GATE` or `BLOCKED` card back to `BUILDING` with your feedback note as highest priority.

```sh
susu reject <task-id> --note "<feedback>" [--server http://127.0.0.1:4310]
```

---

### `susu retry`
Reset `fix_loops` and failure signatures on a `BLOCKED` card and re-queue it (`PLANNING` if spec is empty, otherwise `BUILDING`).

```sh
susu retry <task-id> [--server http://127.0.0.1:4310]
```

---

### `susu abort`
Stop any active worker for the task, remove its isolated worktree, and transition it to `CANCELLED`.

```sh
susu abort <task-id> [--server http://127.0.0.1:4310]
```

---

### `susu rm`
Remove a finished (`MERGED` or `CANCELLED`) task card from the board and database (`DELETE /api/tasks/{id}`), along with its local evidence directory.

```sh
susu rm <task-id> [--server http://127.0.0.1:4310] [--db <path>]
```

---

### `susu pause` / `susu resume`
Pause or resume fleet-wide task dispatches without killing running workers.

```sh
susu pause [--server http://127.0.0.1:4310]
susu resume [--server http://127.0.0.1:4310]
```

---

### `susu config`
Initialize `~/.config/susu/stages.yaml` or print the merged effective routing configuration (global + optional `<repo>/.susu/stages.yaml`), including vendors, timeouts, and custom stage instructions.

```sh
susu config [show|init] [--config <path>] [--repo <path>]
```

---

### `susu doctor`
Verify all required binaries (`git`, `gh`, `bun`, `ffmpeg`, `ffprobe`, `agent-browser`, Chromium), `runners/playwright-proof.ts`, configured vendor CLIs, and `agy usage` telemetry.

```sh
susu doctor
```

---

### `susu completion`
Generate shell autocompletion scripts for `bash`, `zsh`, or `fish`.

```sh
susu completion <bash|zsh|fish>
```

#### Setup Instructions

**Bash:**
```sh
# Load for current session:
source <(susu completion bash)

# Persist (Linux / bash-completion):
mkdir -p ~/.local/share/bash-completion/completions
susu completion bash > ~/.local/share/bash-completion/completions/susu
```

**Zsh:**
```sh
# Ensure a user completions directory is in fpath (e.g. ~/.zfunc):
mkdir -p ~/.zfunc
susu completion zsh > ~/.zfunc/_factory
# In ~/.zshrc:
# fpath=(~/.zfunc $fpath)
# autoload -Uz compinit && compinit
```

**Fish:**
```sh
mkdir -p ~/.config/fish/completions
susu completion fish > ~/.config/fish/completions/susu.fish
```

---

## Stage Instructions & Timeouts Configuration

Stage prompts, models, and timeouts are hot-reloaded before every stage from:
1. Global config: `~/.config/susu/stages.yaml` (also editable via the Web UI **Routing -> Stage Instructions** tab or `PUT /api/config/stages/{stage}/instructions`).
2. Per-repo override: `<repo>/.susu/stages.yaml`.

Timeouts accept Go durations (`45m`, `90m`, `10m`) or `"none"` / `"unlimited"` / `"0"` to disable a limit. On timeout or cancellation, the runner sends `SIGTERM` to the process group with a 5-second grace window before `SIGKILL`.

### GitHub Lifecycle Toggles (`github:` in `stages.yaml`)

All toggles default to `true` when omitted:

```yaml
github:
  comment_on_issue_claim: true   # Post claim comment on linked issue before PLANNING
  comment_on_issue_pr: true      # Post PR link & verification summary on linked issue
  post_pr_evidence_comment: true # Post structured evidence & telemetry comment on the PR
  upload_evidence_gist: true     # Upload verified screenshots to a secret Gist for inline PR display
```
