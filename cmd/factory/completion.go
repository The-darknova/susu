package main

import (
	"fmt"
	"strings"
)

func cmdCompletion(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: factory completion <bash|zsh|fish>")
	}
	script, err := generateCompletion(args[0])
	if err != nil {
		return err
	}
	fmt.Print(script)
	return nil
}

func generateCompletion(shell string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case "bash":
		return bashCompletionScript, nil
	case "zsh":
		return zshCompletionScript, nil
	case "fish":
		return fishCompletionScript, nil
	default:
		return "", fmt.Errorf("unsupported shell %q (expected bash, zsh, or fish)", shell)
	}
}

const bashCompletionScript = `# bash completion for factory -*- shell-script -*-
_factory_completions() {
  local cur prev subcmd
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev=""
  if [[ ${COMP_CWORD} -ge 1 ]]; then
    prev="${COMP_WORDS[COMP_CWORD-1]}"
  fi
  subcmd=""
  if [[ ${COMP_CWORD} -ge 2 ]]; then
    subcmd="${COMP_WORDS[1]}"
  fi

  local cmds="serve add status inspect watch attach validate instruct approve reject abort rm retry pause resume config service doctor completion help"

  if [[ ${COMP_CWORD} -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "${cmds}" -- "${cur}") )
    return 0
  fi

  case "${prev}" in
    --kind)
      COMPREPLY=( $(compgen -W "auto quick research docs system_ops coding" -- "${cur}") )
      return 0
      ;;
    --type)
      COMPREPLY=( $(compgen -W "auto web api cli" -- "${cur}") )
      return 0
      ;;
    --timeout-profile)
      COMPREPLY=( $(compgen -W "standard extended unlimited" -- "${cur}") )
      return 0
      ;;
    --builder)
      COMPREPLY=( $(compgen -W "agy grok claude codex pi omp opencode" -- "${cur}") )
      return 0
      ;;
    --repo|--db|--config|--runner)
      COMPREPLY=( $(compgen -f -- "${cur}") )
      return 0
      ;;
  esac

  case "${subcmd}" in
    serve)
      COMPREPLY=( $(compgen -W "--port --db --concurrency --min-quota --config --runner" -- "${cur}") )
      ;;
    add)
      COMPREPLY=( $(compgen -W "--repo --kind --title --issue --type --priority --builder --depends-on --timeout-profile --server --db" -- "${cur}") )
      ;;
    status|inspect|attach|rm)
      COMPREPLY=( $(compgen -W "--server --db" -- "${cur}") )
      ;;
    watch|validate|instruct|approve|abort|retry|pause|resume)
      COMPREPLY=( $(compgen -W "--server" -- "${cur}") )
      ;;
    reject)
      COMPREPLY=( $(compgen -W "--note --server" -- "${cur}") )
      ;;
    config)
      if [[ ${COMP_CWORD} -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "show init" -- "${cur}") )
      else
        COMPREPLY=( $(compgen -W "--config --repo" -- "${cur}") )
      fi
      ;;
    service)
      if [[ ${COMP_CWORD} -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "install uninstall start stop restart status logs" -- "${cur}") )
      else
        COMPREPLY=( $(compgen -W "--port" -- "${cur}") )
      fi
      ;;
    completion)
      if [[ ${COMP_CWORD} -eq 2 ]]; then
        COMPREPLY=( $(compgen -W "bash zsh fish" -- "${cur}") )
      fi
      ;;
  esac
  return 0
}

complete -F _factory_completions factory
`

const zshCompletionScript = `#compdef factory

_factory() {
  local -a commands
  commands=(
    'serve:Start orchestrator daemon, API, SSE stream, and Web Board'
    'add:Queue a new task card'
    'status:Show live quota summary and task statuses'
    'inspect:Print full task JSON, spec, run history, and evidence manifest'
    'watch:Stream live agent console events via SSE or offline log'
    'attach:Attach to task worktree via hc or interactive shell'
    'validate:Mark HUMAN_GATE task DONE cleanly'
    'instruct:Send a free-text command or instruction to Planner at HUMAN_GATE'
    'approve:Push verified branch, create PR, clean worktree, mark MERGED'
    'reject:Return HUMAN_GATE or BLOCKED card to BUILDING with feedback'
    'abort:Cancel card and remove its worktree'
    'rm:Remove a finished (MERGED or CANCELLED) card'
    'retry:Reset fix loops and retry a BLOCKED card'
    'pause:Pause new task dispatches fleet-wide'
    'resume:Resume new task dispatches fleet-wide'
    'config:Show or initialize stages.yaml routing config'
    'service:Manage systemd user daemon service'
    'doctor:Verify vendor CLIs, Playwright, Chromium, ffmpeg, gh, and quota'
    'completion:Generate shell completion script (bash, zsh, fish)'
    'help:Show CLI usage'
  )

  _arguments -C \
    '1:command:->cmd' \
    '*::arg:->args'

  case "$state" in
    cmd)
      _describe -t commands 'factory commands' commands
      ;;
    args)
      case "$line[1]" in
        serve)
          _arguments \
            '--port[HTTP port]:port:' \
            '--db[SQLite database path]:file:_files' \
            '--concurrency[Max concurrent workers]:count:' \
            '--min-quota[Minimum AGY quota percentage]:pct:' \
            '--config[Path to stages.yaml]:file:_files' \
            '--runner[Path to playwright-proof.ts]:file:_files'
          ;;
        add)
          _arguments \
            '--repo[Optional repository directory path]:dir:_directories' \
            '--kind[Task kind]:kind:(auto quick research docs system_ops coding)' \
            '--title[Short card title]:title:' \
            '--issue[GitHub issue number or URL]:issue:' \
            '--type[Project type]:type:(auto web api cli)' \
            '--priority[Priority 1-5]:priority:(1 2 3 4 5)' \
            '--builder[Primary builder vendor]:vendor:(agy grok claude codex pi omp opencode)' \
            '--depends-on[Comma-separated parent task IDs]:ids:' \
            '--timeout-profile[Timeout profile]:profile:(standard extended unlimited)' \
            '--server[Running daemon URL]:url:' \
            '--db[Fallback SQLite path]:file:_files' \
            '*:goal:'
          ;;
        status|inspect|attach|rm)
          _arguments '--server[Daemon URL]:url:' '--db[Fallback SQLite path]:file:_files'
          ;;
        watch|validate|instruct|approve|abort|retry|pause|resume)
          _arguments '--server[Daemon URL]:url:'
          ;;
        reject)
          _arguments '--note[Feedback note for builder]:note:' '--server[Daemon URL]:url:'
          ;;
        config)
          _arguments '1:action:(show init)' '--config[Path to stages.yaml]:file:_files' '--repo[Repo path]:dir:_directories'
          ;;
        service)
          _arguments '1:action:(install uninstall start stop restart status logs)' '--port[Daemon port]:port:'
          ;;
        completion)
          _arguments '1:shell:(bash zsh fish)'
          ;;
      esac
      ;;
  esac
}

compdef _factory factory
`

const fishCompletionScript = `# fish completion for factory
complete -c factory -f

set -l __factory_cmds serve add status inspect watch attach validate instruct approve reject abort rm retry pause resume config service doctor completion help

complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a serve -d "Start orchestrator daemon and Web Board"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a add -d "Queue a new task card"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a status -d "Show live quota and task statuses"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a inspect -d "Inspect task JSON, runs, and evidence"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a watch -d "Stream live agent console events"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a attach -d "Open shell in isolated task worktree"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a validate -d "Mark HUMAN_GATE task DONE cleanly"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a instruct -d "Send free-text instruction to Planner"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a approve -d "Push verified branch and create PR"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a reject -d "Return card to builder with feedback"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a abort -d "Cancel task and remove worktree"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a rm -d "Remove a finished card"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a retry -d "Retry a blocked task"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a pause -d "Pause fleet dispatches"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a resume -d "Resume fleet dispatches"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a config -d "Show or initialize stages.yaml"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a service -d "Manage systemd user daemon service"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a doctor -d "Verify binaries, Playwright, and quota"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a completion -d "Generate shell completion script"
complete -c factory -n "not __fish_seen_subcommand_from $__factory_cmds" -a help -d "Show CLI usage"

# serve flags
complete -c factory -n "__fish_seen_subcommand_from serve" -l port -d "HTTP port"
complete -c factory -n "__fish_seen_subcommand_from serve" -l db -r -d "SQLite DB path"
complete -c factory -n "__fish_seen_subcommand_from serve" -l concurrency -d "Max concurrent workers"
complete -c factory -n "__fish_seen_subcommand_from serve" -l min-quota -d "Minimum AGY quota pct"
complete -c factory -n "__fish_seen_subcommand_from serve" -l config -r -d "Path to stages.yaml"
complete -c factory -n "__fish_seen_subcommand_from serve" -l runner -r -d "Path to playwright-proof.ts"

# add flags
complete -c factory -n "__fish_seen_subcommand_from add" -l repo -r -d "Optional repository directory path"
complete -c factory -n "__fish_seen_subcommand_from add" -l kind -xa "auto quick research docs system_ops coding" -d "Task kind"
complete -c factory -n "__fish_seen_subcommand_from add" -l title -d "Optional card title"
complete -c factory -n "__fish_seen_subcommand_from add" -l issue -d "GitHub issue number or URL"
complete -c factory -n "__fish_seen_subcommand_from add" -l type -xa "auto web api cli" -d "Project type"
complete -c factory -n "__fish_seen_subcommand_from add" -l priority -xa "1 2 3 4 5" -d "Priority 1-5"
complete -c factory -n "__fish_seen_subcommand_from add" -l builder -xa "agy grok claude codex pi omp opencode" -d "Primary builder vendor"
complete -c factory -n "__fish_seen_subcommand_from add" -l depends-on -d "Comma-separated parent task IDs"
complete -c factory -n "__fish_seen_subcommand_from add" -l timeout-profile -xa "standard extended unlimited" -d "Timeout profile"
complete -c factory -n "__fish_seen_subcommand_from add" -l server -d "Daemon URL"
complete -c factory -n "__fish_seen_subcommand_from add" -l db -r -d "Fallback SQLite path"

# reject / watch / status / inspect / attach flags
complete -c factory -n "__fish_seen_subcommand_from reject" -l note -d "Feedback note for builder"
complete -c factory -n "__fish_seen_subcommand_from status inspect attach watch validate instruct approve reject abort rm retry pause resume" -l server -d "Daemon URL"
complete -c factory -n "__fish_seen_subcommand_from status inspect attach rm" -l db -r -d "Fallback SQLite path"

# config subcommands & flags
complete -c factory -n "__fish_seen_subcommand_from config; and not __fish_seen_subcommand_from show init" -a "show init"
complete -c factory -n "__fish_seen_subcommand_from config" -l config -r -d "Path to stages.yaml"
complete -c factory -n "__fish_seen_subcommand_from config" -l repo -r -d "Optional repo path"

# service subcommands & flags
complete -c factory -n "__fish_seen_subcommand_from service; and not __fish_seen_subcommand_from install uninstall start stop restart status logs" -a "install uninstall start stop restart status logs"
complete -c factory -n "__fish_seen_subcommand_from service" -l port -d "Daemon port"

# completion subcommands
complete -c factory -n "__fish_seen_subcommand_from completion; and not __fish_seen_subcommand_from bash zsh fish" -a "bash zsh fish"
`
