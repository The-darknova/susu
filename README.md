# agent-factory

Autonomous multi-agent software engineering orchestrator built in Go + embedded React/Vite. It coordinates any CLI coding agent (`agy`, `grok`, `claude`, `codex`, `pi`, `omp`, `opencode`, or custom CLIs) across isolated Git worktrees, enforces hard quota limits and idle watchdogs in code, runs cross-lab adversarial code and real-Chromium visual audits, and hands you a fail-closed video + screenshot evidence bundle for final PR approval.

---

## Core Principles

- **Human at Intake and Final Gate Only**: Drop a task goal at the start, then review verified video/screenshot/diff evidence and click **Approve & Push PR** at the end. Agents coordinate planning, implementation, verification, and auditing autonomously via typed JSON contracts.
- **Zero Target Repo Pollution**: Every task runs inside an external Git worktree under `~/.local/share/agent-factory/worktrees/`. Your working repositories stay untouched until you approve a PR.
- **Cross-Lab Adversarial Auditing**: The auditor model family is always enforced to differ from the builder model family (`agy` <-> `grok`, or `claude-opus-5-5` fallback) so no model grades its own work.
- **Fail-Closed Media Evidence**: Web tasks cannot enter `HUMAN_GATE` unless Playwright captures desktop + mobile `.png` screenshots and a walkthrough `.mp4` video with `0` console/5xx errors, matching `commit_sha`, valid SHA-256 digests, and `ffprobe` duration `> 0`.
- **Code-Enforced Governance**: Quota floors (`agy usage` polling), max fix-loop caps, SHA-256 failure-cycle breakers, and activity-based idle watchdogs live in Go orchestrator code, never in prompts.

---

## Architecture & Kanban State Machine

```text
  [ YOU ] ---> (1) factory add / Web Board "+ New Task"
                        |
                        v
  +=======================================================================+
  |           AGENT FACTORY CONTROL PLANE (Go + SQLite + SSE)             |
  |  State Machine | Quota Floor | Idle Watchdog | SHA-256 Cycle Breaker  |
  +=======================================================================+
        |                   |                   |                 |
        v                   v                   v                 v
  [1. PLANNING]       [2. BUILDING]      [3. VERIFYING]    [4. STATIC_AUDIT]
  Architect agent     Worker in external Deterministic     Cross-lab hostile
  writes TaskSpec +   Git worktree       build/lint/tests  diff + spec audit
  owned_files lock    (commits branch)   (zero LLM cost)   (APPROVED|REVISE)
        |                   |                   |                 |
        +-------------------+---< auto-fix <----+---< REVISE <----+
                            (max 2 loops, SHA-256 cycle breaker)
                                                                  |
                                                                  v
                                                           [5. LIVE_PROOF]
                                                           Ephemeral port +
                                                           Playwright .mp4/.png
                                                           + agent-browser QA +
                                                           ValidateEvidence
                                                                  |
                                                                  v
  [ YOU ] <--- (2) HUMAN_GATE (notify-send + Web Board Drawer)
                   Video Player | Screenshots | Run History | Git Diff
                   [Approve & Push PR] | [Request Changes] | [Abort]
```

### Kanban Lanes

| Lane | Owner | Purpose |
| :--- | :--- | :--- |
| `INTAKE` | Human | Newly queued goal awaiting decomposition. |
| `PLANNING` | Planner Agent | Inspects target repo and emits strict `TaskSpec` JSON (`project_type`, `acceptance_criteria`, `owned_files`, `verify_commands`, `dev_command`, `dev_ready_url`). |
| `READY` | Orchestrator | Waits for concurrency slot and verifies zero `owned_files` overlap with active cards. |
| `BUILDING` | Builder Agent | Creates `factory/<id>-<slug>` worktree, implements code + tests, commits changes. On retries, inspects `git status`/`git diff` and continues from partial work. |
| `VERIFYING` | Shell Runner | Executes deterministic `verify_commands` inside the worktree (0 LLM tokens). |
| `STATIC_AUDIT` | Cross-Lab Auditor | Reviews `git diff` against `TaskSpec` and emits `APPROVED`, `REVISE`, or `ESCALATE`. |
| `LIVE_PROOF` | Playwright + Auditor | Boots app on ephemeral port (`4400-4499`), captures `.mp4` + `.png` + `trace.zip`, runs multimodal/exploratory `agent-browser` QA, and passes fail-closed `ValidateEvidence`. |
| `HUMAN_GATE` | Human | Fires desktop `notify-send`. Awaits **Approve & Push PR** (`git push` + `gh pr create`), **Request Changes**, or **Abort**. |
| `MERGED` / `BLOCKED` / `CANCELLED` | Terminal / Paused | PR created (`MERGED`), circuit breaker tripped (`BLOCKED`), or aborted (`CANCELLED`). |

---

## Installation & Quick Start

### Prerequisites
- Go `1.27+`
- Bun `1.4+`
- `git`, `gh` (authenticated for PR creation), `ffmpeg`, `ffprobe`, Chromium (`/usr/sbin/chromium` or Playwright cache)
- `agent-browser` CLI (`bun add -g agent-browser`)
- At least one configured coding CLI (`agy`, `grok`, `claude`, `codex`, `pi`, `omp`, `opencode`)

### Build, Install & Verify

```sh
make check          # Runs go vet, tsc --noEmit, go test -race ./..., and builds bin/factory
make install        # Symlinks bin/factory -> ~/.local/bin/factory and installs the agent-factory skill
factory doctor      # Verifies all binaries, Playwright runner, and agy usage telemetry
```

`make install` installs both `~/.local/bin/factory` and the bundled `agent-factory` skill at `~/.agents/skills/agent-factory`, allowing any AI agent (`agy`, `grok`, etc.) to control the orchestrator in natural language.

### Start the Daemon & Dispatch a Task

```sh
factory serve --port 4310
```

Open the Web Control Board at `http://127.0.0.1:4310`, or dispatch from your terminal:

```sh
factory add "Add dark mode toggle with persistent state" --repo ~/allprojects/my-app --type web
```

---

## CLI Reference

| Command | Description |
| :--- | :--- |
| `factory serve [--port 4310] [--db <path>] [--config <path>] [--concurrency 2] [--min-quota 20] [--runner <path>]` | Start the orchestrator daemon, API, SSE stream, and embedded Web Board. |
| `factory service [install\|uninstall\|start\|stop\|restart\|status\|logs] [--port 4310]` | Manage the `systemd --user` background daemon (`~/.config/systemd/user/agent-factory.service`). |
| `factory add "<goal>" --repo <path> [--title "..."] [--type auto\|web\|api\|cli] [--priority 1-5] [--builder <vendor>] [--depends-on id1,id2] [--timeout-profile standard\|extended\|unlimited]` | Queue a new task card (optionally waiting for parent tasks or overriding timeout profile). |
| `factory status` | Show live `agy` quota summary and all task statuses. |
| `factory inspect <task-id>` | Print full task JSON, spec, run history (with token counts), and verified evidence manifest. |
| `factory watch [task-id] [--server http://127.0.0.1:4310]` | Stream formatted live agent activity (`[TOOL]`, `[OUT]`, `[ERR]`, `[DONE]`) via SSE, or read the latest offline `.jsonl` log. |
| `factory attach <task-id>` | Attach to the task's isolated worktree via `herdr-core` (`hc`) or open an interactive `$SHELL`. |
| `factory approve <task-id>` | Push the verified branch, open a GitHub PR (`gh pr create`), clean up the worktree, and mark `MERGED`. |
| `factory reject <task-id> --note "<feedback>"` | Return a `HUMAN_GATE` or `BLOCKED` card to `BUILDING` with your instructions. |
| `factory retry <task-id>` | Reset fix loops and retry a `BLOCKED` card. |
| `factory abort <task-id>` | Cancel an active/parked card and remove its worktree. |
| `factory pause` / `factory resume` | Pause or resume new task dispatches fleet-wide. |
| `factory config [show\|init] [--config <path>] [--repo <path>]` | Initialize `~/.config/agent-factory/stages.yaml` or inspect active stage routing and installed vendors. |
| `factory doctor` | Verify configured vendor binaries, `agent-browser`, Chromium, `ffmpeg`, `ffprobe`, `gh`, `git`, `bun`, and `agy usage`. |
| `factory completion <bash\|zsh\|fish>` | Generate shell autocompletion script for Bash, Zsh, or Fish. |

See [docs/CLI.md](./docs/CLI.md) for full flag documentation and shell completion setup:

```sh
# Bash / Zsh / Fish autocompletion
source <(factory completion bash)
factory completion fish > ~/.config/fish/completions/factory.fish
```

---

## Stage Routing, Fallbacks & Pluggable CLI Vendors

Routing is hot-reloaded before every stage from:
1. Global config: `~/.config/agent-factory/stages.yaml`
2. Optional per-repo override: `<repo>/.factory/stages.yaml`

### Built-in Vendor Presets

`agent-factory` ships with presets for 7 CLIs and supports any custom CLI under `vendors:`:

| Vendor | Default Model | Schema Mode | Key Behavior |
| :--- | :--- | :--- | :--- |
| `agy` | `gemini-4-neon` | `file` (`--json-schema`) | Runs with `--output-format stream-json --print-timeout {TIMEOUT} --sandbox` |
| `grok` | `composer-2.5` | `prompt` | Runs with `--output-format stream-json --max-turns {MAX_TURNS} --sandbox enabled` |
| `claude` | `sonnet` | `inline` (`--json-schema`) | Runs with `--output-format stream-json --verbose --dangerously-skip-permissions` |
| `codex` | `gpt-5-codex` | `prompt` | Runs `codex exec --model {MODEL} --full-auto {PROMPT}` |
| `pi` | `default` | `prompt` | Runs `pi -p --mode json --model {MODEL} {PROMPT}` |
| `omp` | `default` | `prompt` | Runs `omp -p --mode json --model {MODEL} {PROMPT}` |
| `opencode` | `default` | `prompt` | Runs `opencode run --auto --format json -m {MODEL} {PROMPT}` |

### Example `stages.yaml`

```yaml
quota:
  min_agy_pct: 20
  max_concurrency: 2
  max_fix_loops: 2

vendors:
  my-custom-agent:
    bin: my-agent-cli
    default_model: fast-v1
    args: ["-p", "{PROMPT}", "--model", "{MODEL}", "--cwd", "{WORKDIR}"]
    schema_mode: prompt # file | inline | prompt

stages:
  planning:
    primary:  { vendor: agy,  model: gemini-4-hydrogen-high, max_turns: 20, timeout: 45m, idle_timeout: 8m }
    fallback: { vendor: grok, model: grok-4.7,               max_turns: 15, timeout: 45m, idle_timeout: 8m }

  building:
    instructions: | # Optional custom role/rules prompt (editable via Web UI or YAML)
      You are an autonomous Software Engineer working inside an isolated Git worktree.
      Implement the task completely and cleanly (production-ready code, tests, no placeholders).
    primary:  { vendor: agy,  model: gemini-4-neon,          max_turns: 30, timeout: 90m, idle_timeout: 10m }
    fallback: { vendor: grok, model: composer-2.5,           max_turns: 30, timeout: 90m, idle_timeout: 10m }

  static_audit:
    enforce_cross_lab: true
    primary:            { vendor: grok, model: grok-4.7,               max_turns: 16, timeout: 45m, idle_timeout: 8m }
    fallback:           { vendor: agy,  model: gemini-4-hydrogen-high, max_turns: 16, timeout: 45m, idle_timeout: 8m }
    cross_lab_fallback: { vendor: grok, model: claude-opus-5-5,        max_turns: 16, timeout: 45m, idle_timeout: 8m }

  live_proof:
    enforce_cross_lab: true
    primary:            { vendor: grok, model: grok-4.7,               max_turns: 16, timeout: 45m, idle_timeout: 8m }
    fallback:           { vendor: agy,  model: gemini-4-hydrogen-high, max_turns: 16, timeout: 45m, idle_timeout: 8m }
    cross_lab_fallback: { vendor: grok, model: claude-opus-5-5,        max_turns: 16, timeout: 45m, idle_timeout: 8m }
```

### Timeout, Liveness Watchdog & Stage Instructions
- **Activity Watchdog (`idle_timeout`)**: Resets on stdout/stderr lines AND shallow worktree file/index modifications (`latestWorktreeMod`), so long quiet test suites or builds stay alive. Emits a soft `[WARN]` at 50% idle and supports `"none"`/`"unlimited"`/`"0"` to disable.
- **Graceful Termination (`SIGTERM` -> `SIGKILL`)**: On timeout or abort, sends `SIGTERM` to the process group with a 5-second grace window so the CLI flushes logs and token usage before falling back to `SIGKILL`.
- **Per-Task Timeout Profiles**: Dispatch tasks with `--timeout-profile standard|extended|unlimited` (`1x`, `2x`, or disabled) via CLI or the Web UI **+ New Task** modal.
- **Custom Stage Instructions**: Override per-stage role/rule instructions under `stages.<stage>.instructions` in `~/.config/agent-factory/stages.yaml`, `<repo>/.factory/stages.yaml`, or via the **Routing -> Stage Instructions** tab in the Web UI (dynamic goal, spec, diff, evidence, and JSON schemas remain enforced automatically).
- **Automatic Fallback**: If a primary agent fails, times out, or `agy` remaining quota drops below `min_agy_pct`, the orchestrator switches once to `fallback` and records the exact vendor/model and token counts in `task_runs`.
- **SHA-256 Cycle Breaker**: Hashes `(stage + normalized error + git diff hash)` on every failure. Repeating the exact same failure or exceeding `max_fix_loops` moves the card to `BLOCKED` and fires `notify-send`.

---

## Real Browser Proof Engine & Evidence Gate

Stage 5 (`LIVE_PROOF`) combines two real Chromium layers:
1. **Deterministic Proof Runner (`runners/playwright-proof.ts`)**: For `web`, boots your app on an isolated ephemeral port (`4400-4499`), records a `1280x720` `.webm` video (transcoded to H.264 `.mp4` via `ffmpeg`), captures desktop (`1280x720`) + mobile (`390x844`) PNGs, saves `trace.zip` and `console_errors.json`, and writes `evidence.json` with SHA-256 digests. For `cli` and `api` tasks, captures real verification command outputs + live HTTP probe traces (`http_trace.json`) and renders a Chromium transcript proof PNG + `.mp4` video.
2. **Feature-Proof Verification (`agent-browser` CLI)**: The opposite-vendor Auditor is instructed to prove **what changed** (not just that the app boots). If the initial automated capture only shows the default landing state, the auditor exercises the changed flow in Chromium, saves feature-proof screenshots (`03-*.png`) or `feature-walkthrough.mp4` into the evidence directory, and `RegisterAdditionalEvidence` registers their SHA-256 digests into `evidence.json`.
3. **Fail-Closed `ValidateEvidence`**: Refuses `HUMAN_GATE` promotion if `evidence.commit_sha != HEAD`, any file hash mismatches, `ffprobe` video duration `<= 0`, or browser console/5xx errors occurred.

---

## Web Control Board & Live Agent Console

Served at `http://127.0.0.1:4310`:
- **Living Telemetry HUD & Filters**: Live SSE connection pill (`LIVE`/`SYNCING`/`OFFLINE`), active worker equalizer, `AGY 5h` / `AGY Wk` / `Claude/GPT` quota gauges with reset tooltips, status KPI filter pills, live event ticker, search bar, **Pause motion** accessibility toggle, and custom SVG favicon.
- **Routing & Stage Instructions Modal**: Tabbed inspector for **Models & Caps** and **Stage Instructions** (live edit/reset of `planning`, `building`, `static_audit`, and `live_proof` prompts).
- **Task Drawer**:
  - **Pipeline Stepper**: Visual 6-stage lifecycle tracker (`Intake` -> `Plan` -> `Build` -> `Verify & Audit` -> `Human Gate` -> `Merged`) plus copyable ID/branch/CLI pills.
  - **Live Agent Console**: Task-scoped SSE stream with color-coded `[TOOL]`, `[OUT]`, `[ERR]`, and `[DONE]` output plus a **Stop / Abort Worker** button for active workers.
  - **Stage Run History**: Audit table showing every stage's `Agent`, `Model`, `Exit`, `Tokens` (with input/output/cache breakdown tooltip and total badge), and `Duration`.
  - **Human Gate Media Reviewer**: HTTP Range HTML5 `<video controls>` player, clickable keyframe + feature-proof screenshot gallery, colorized `git diff` viewer, **Approve & Push PR**, **Request Changes**, and **Abort**.

---

## Natural-Language Control Skill

The bundled skill at `.agents/skills/agent-factory/SKILL.md` (installed to `~/.agents/skills/agent-factory` via `make install`) enables any agent session to dispatch tasks, monitor live output, adjust `stages.yaml`, and summarize verified Human Gate evidence bundles before asking your permission to run `factory approve <id>`.

---

## Runtime Paths & Development

| Path | Contents |
| :--- | :--- |
| `~/.config/agent-factory/stages.yaml` | Global stage routing, vendor presets, quota floors, and timeouts |
| `~/.local/share/agent-factory/factory.db` | SQLite database (WAL mode) |
| `~/.local/share/agent-factory/worktrees/` | External isolated Git worktrees per task |
| `~/.local/share/agent-factory/logs/` | Raw NDJSON agent run transcripts (`<task>-<stage>-<ts>.jsonl`) |
| `~/.local/share/agent-factory/evidence/<task-id>/` | Captured `.mp4`, `.png` keyframes, `trace.zip`, `console_errors.json`, and `evidence.json` |

### Development Commands

```sh
make build-web   # Build React/Vite UI into internal/server/dist
make build       # Build single binary bin/factory
make test        # Run go test -race ./...
make lint        # Run go vet ./... and bunx tsc --noEmit
make check       # Full lint + test + build gate
```

See [AGENTS.md](./AGENTS.md), [docs/ROADMAP.md](./docs/ROADMAP.md), and [docs/adr/0001-initial-architecture.md](./docs/adr/0001-initial-architecture.md) for engineering notes and ADRs.
