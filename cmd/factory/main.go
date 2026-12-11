package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/danny/agent-factory/internal/adapters"
	ghclient "github.com/danny/agent-factory/internal/github"
	"github.com/danny/agent-factory/internal/orchestrator"
	"github.com/danny/agent-factory/internal/quota"
	"github.com/danny/agent-factory/internal/server"
	"github.com/danny/agent-factory/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	sub := os.Args[1]
	args := os.Args[2:]

	var err error
	switch sub {
	case "serve":
		err = cmdServe(args)
	case "add":
		err = cmdAdd(args)
	case "status":
		err = cmdStatus(args)
	case "inspect":
		err = cmdInspect(args)
	case "watch":
		err = cmdWatch(args)
	case "attach":
		err = cmdAttach(args)
	case "approve":
		err = cmdApprove(args)
	case "validate":
		err = cmdValidate(args)
	case "instruct":
		err = cmdInstruct(args)
	case "reject":
		err = cmdReject(args)
	case "abort":
		err = cmdAbort(args)
	case "rm", "delete":
		err = cmdRemove(args)
	case "retry":
		err = cmdRetry(args)
	case "pause":
		err = cmdPauseResume(args, true)
	case "resume":
		err = cmdPauseResume(args, false)
	case "config":
		err = cmdConfig(args)
	case "service":
		err = cmdService(args)
	case "doctor":
		err = cmdDoctor()
	case "completion":
		err = cmdCompletion(args)
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", sub)
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`agent-factory - Autonomous Multi-Agent Orchestrator (agy + grok)

Usage:
  factory serve [--port 4310] [--db <path>] [--config <path>] [--concurrency 2] [--min-quota 20] [--runner <path>]
  factory add "<goal>" [--repo <path>] [--kind auto|quick|research|docs|system_ops|coding] [--title "..."] [--issue <num|url>] [--type auto|web|api|cli] [--priority 3] [--builder <vendor>] [--depends-on id1,id2] [--timeout-profile standard|extended|unlimited]
  factory status
  factory inspect <task-id>
  factory watch [task-id] [--server http://127.0.0.1:4310]
  factory attach <task-id>
  factory validate <task-id>
  factory instruct <task-id> "<instruction>"
  factory approve <task-id>
  factory reject <task-id> --note "<feedback>"
  factory retry <task-id>
  factory abort <task-id>
  factory rm <task-id>
  factory pause | resume
  factory config [show|init] [--config <path>] [--repo <path>]
  factory service [install|uninstall|start|stop|restart|status|logs] [--port 4310]
  factory doctor
  factory completion <bash|zsh|fish>
`)
}

func defaultDBPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "agent-factory", "factory.db")
}

func defaultRunnerScript() string {
	exe, err := os.Executable()
	if err == nil {
		realExe, rErr := filepath.EvalSymlinks(exe)
		if rErr == nil {
			exe = realExe
		}
		cand := filepath.Join(filepath.Dir(exe), "..", "runners", "playwright-proof.ts")
		if _, stErr := os.Stat(cand); stErr == nil {
			abs, _ := filepath.Abs(cand)
			return abs
		}
	}
	return "/home/danny/allprojects/agent-factory/runners/playwright-proof.ts"
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	port := fs.Int("port", 4310, "HTTP port for Web Board and API")
	dbPath := fs.String("db", defaultDBPath(), "SQLite database file path")
	concurrency := fs.Int("concurrency", 2, "Maximum concurrent workers")
	minQuota := fs.Int("min-quota", 20, "Minimum AGY remaining quota percentage")
	cfgPath := fs.String("config", quota.DefaultConfigPath(), "Path to stages.yaml")
	runner := fs.String("runner", defaultRunnerScript(), "Path to playwright-proof.ts")
	_ = fs.Parse(args)

	s, err := store.Open(*dbPath)
	if err != nil {
		return err
	}
	defer s.Close()

	orch := orchestrator.New(s, orchestrator.Config{
		MaxConcurrency: *concurrency,
		MinAgyQuotaPct: *minQuota,
		ConfigPath:     *cfgPath,
		RunnerScript:   *runner,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go orch.Start(ctx)

	srv := server.New(s, orch)
	httpSrv := &http.Server{
		Addr:              fmt.Sprintf("127.0.0.1:%d", *port),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	fmt.Printf("Agent Factory listening on http://127.0.0.1:%d (db: %s)\n", *port, *dbPath)
	if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func cmdAdd(args []string) error {
	fs := flag.NewFlagSet("add", flag.ExitOnError)
	repo := fs.String("repo", "", "Optional repository directory path")
	kind := fs.String("kind", "auto", "Task kind: auto|quick|research|docs|system_ops|coding")
	title := fs.String("title", "", "Optional short card title")
	issue := fs.String("issue", "", "Optional GitHub issue number or URL (e.g. 42 or https://github.com/owner/repo/issues/42)")
	ptype := fs.String("type", "auto", "Project type (for coding): auto|web|api|cli")
	priority := fs.Int("priority", 3, "Priority 1-5")
	builder := fs.String("builder", "agy", "Primary builder vendor")
	dependsOn := fs.String("depends-on", "", "Comma-separated parent task IDs that must complete first")
	timeoutProfile := fs.String("timeout-profile", "standard", "Timeout profile: standard|extended|unlimited")
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Running daemon URL")
	dbPath := fs.String("db", defaultDBPath(), "Fallback SQLite path if daemon is offline")
	_ = fs.Parse(args)

	goal := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if goal == "" && strings.TrimSpace(*issue) == "" {
		return fmt.Errorf("usage: factory add \"<goal>\" [--repo <path>] [--kind auto|quick|research|docs|system_ops|coding]")
	}
	var absRepo string
	if strings.TrimSpace(*repo) != "" {
		var err error
		absRepo, err = filepath.Abs(*repo)
		if err != nil {
			return err
		}
	}

	issueRef := strings.TrimSpace(*issue)
	if issueRef != "" {
		parsedRef, ok := ghclient.ParseIssueRef(issueRef)
		if !ok {
			return fmt.Errorf("invalid --issue reference %q (expected 42, #42, owner/repo#42, or GitHub issue URL)", issueRef)
		}
		issueRef = parsedRef.Normalized()
		if goal == "" {
			if absRepo == "" {
				return fmt.Errorf("--repo is required when fetching issue %s without an explicit goal", issueRef)
			}
			details, vErr := ghclient.New().ViewIssue(context.Background(), absRepo, issueRef)
			if vErr != nil {
				return fmt.Errorf("fetch issue %s: %w", issueRef, vErr)
			}
			if strings.TrimSpace(*title) == "" && strings.TrimSpace(details.Title) != "" {
				*title = strings.TrimSpace(details.Title)
			}
			goal = strings.TrimSpace(details.Body)
			if goal == "" {
				goal = strings.TrimSpace(details.Title)
			}
			if goal == "" {
				return fmt.Errorf("issue %s has empty title and body; pass an explicit goal", issueRef)
			}
			if strings.TrimSpace(details.URL) != "" {
				issueRef = strings.TrimSpace(details.URL)
			}
		}
	}

	var deps []string
	for _, d := range strings.Split(*dependsOn, ",") {
		d = strings.TrimSpace(d)
		if d != "" {
			deps = append(deps, d)
		}
	}

	payload := map[string]any{
		"title":           *title,
		"goal":            goal,
		"repo_path":       absRepo,
		"task_kind":       *kind,
		"project_type":    *ptype,
		"priority":        *priority,
		"builder_agent":   *builder,
		"depends_on":      deps,
		"timeout_profile": *timeoutProfile,
		"issue_ref":       issueRef,
	}
	var respTask store.Task
	if err := postJSON(*serverURL+"/api/tasks", payload, &respTask); err == nil {
		fmt.Printf("Created %s [%s/%s] (%s)\n", respTask.ID, respTask.Status, respTask.TaskKind, respTask.Title)
		return nil
	}

	// Fallback to direct SQLite insert if daemon is not running yet.
	s, err := store.Open(*dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, err := s.CreateTask(store.CreateTaskInput{
		Title:          *title,
		Goal:           goal,
		RepoPath:       absRepo,
		TaskKind:       store.TaskKind(*kind),
		ProjectType:    store.ProjectType(*ptype),
		Priority:       *priority,
		BuilderAgent:   store.AgentVendor(*builder),
		DependsOn:      deps,
		TimeoutProfile: *timeoutProfile,
		IssueRef:       issueRef,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Created %s [%s/%s] (queued in SQLite; start daemon with `factory serve`)\n", t.ID, t.Status, t.TaskKind)
	return nil
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	dbPath := fs.String("db", defaultDBPath(), "Fallback SQLite path")
	_ = fs.Parse(args)

	var tasks []*store.Task
	var resp struct {
		Tasks []*store.Task `json:"tasks"`
	}
	if err := getJSON(*serverURL+"/api/tasks", &resp); err == nil {
		tasks = resp.Tasks
	} else {
		s, err := store.Open(*dbPath)
		if err != nil {
			return err
		}
		defer s.Close()
		tasks, err = s.ListTasks()
		if err != nil {
			return err
		}
	}

	snap := quota.PollAgyUsage(context.Background())
	fmt.Printf("AGY Quota: Gemini 5h=%d%% | Weekly=%d%% | Tasks=%d\n", snap.GeminiFiveHour, snap.GeminiWeekly, len(tasks))
	fmt.Println(strings.Repeat("-", 96))
	for _, t := range tasks {
		kind := string(t.TaskKind)
		if kind == "" {
			kind = "auto"
		}
		stateLabel := string(t.Status)
		if t.SubStage != "" {
			stateLabel += " (" + t.SubStage + ")"
		}
		prefix := ""
		if t.ParentID != "" {
			prefix = "  -> "
		}
		fmt.Printf("%-10s %-10s %-24s %-11s %s%s\n", t.ID, kind, stateLabel, t.BuilderAgent+"->"+t.AuditorAgent, prefix, t.Title)
	}
	return nil
}

func cmdInspect(args []string) error {
	fs := flag.NewFlagSet("inspect", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	dbPath := fs.String("db", defaultDBPath(), "Fallback SQLite path")
	_ = fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: factory inspect <task-id>")
	}
	id := fs.Args()[0]

	var detail map[string]any
	if err := getJSON(*serverURL+"/api/tasks/"+id, &detail); err == nil {
		b, _ := json.MarshalIndent(detail, "", "  ")
		fmt.Println(string(b))
		return nil
	}

	s, err := store.Open(*dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, err := s.GetTask(id)
	if err != nil {
		return err
	}
	ev, _ := s.GetEvidence(id)
	children, _ := s.ListChildTasks(id)
	msgs, _ := s.ListTaskMessages(id)
	b, _ := json.MarshalIndent(map[string]any{"task": t, "evidence": ev, "children": children, "messages": msgs}, "", "  ")
	fmt.Println(string(b))
	return nil
}

func cmdValidate(args []string) error {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	_ = fs.Parse(args)
	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: factory validate <task-id>")
	}
	id := fs.Args()[0]
	var t store.Task
	if err := postJSON(*serverURL+"/api/tasks/"+id+"/validate", map[string]any{}, &t); err != nil {
		return err
	}
	fmt.Printf("Validated %s -> %s\n", t.ID, t.Status)
	return nil
}

func cmdInstruct(args []string) error {
	fs := flag.NewFlagSet("instruct", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	_ = fs.Parse(args)
	if len(fs.Args()) < 2 {
		return fmt.Errorf("usage: factory instruct <task-id> \"<instruction>\"")
	}
	id := fs.Args()[0]
	instruction := strings.TrimSpace(strings.Join(fs.Args()[1:], " "))
	if instruction == "" {
		return fmt.Errorf("instruction cannot be empty")
	}
	var res orchestrator.InstructResult
	if err := postJSON(*serverURL+"/api/tasks/"+id+"/instruct", map[string]string{"instruction": instruction}, &res); err != nil {
		return err
	}
	fmt.Printf("[%s] Mode: %s | Status: %s\n\n%s\n", res.Task.ID, res.Directive.Mode, res.Task.Status, res.Directive.ReplyMarkdown)
	for _, l := range res.ActionLogs {
		fmt.Printf("- %s\n", l)
	}
	return nil
}

func cmdApprove(args []string) error {
	fs := flag.NewFlagSet("approve", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	_ = fs.Parse(args)
	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: factory approve <task-id>")
	}
	id := fs.Args()[0]
	var t store.Task
	if err := postJSON(*serverURL+"/api/tasks/"+id+"/approve", map[string]any{}, &t); err != nil {
		return err
	}
	fmt.Printf("Approved %s -> %s (PR: %s)\n", t.ID, t.Status, t.PRURL)
	return nil
}

func cmdReject(args []string) error {
	fs := flag.NewFlagSet("reject", flag.ExitOnError)
	note := fs.String("note", "", "Feedback note for builder")
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	_ = fs.Parse(args)
	if len(fs.Args()) < 1 || strings.TrimSpace(*note) == "" {
		return fmt.Errorf("usage: factory reject <task-id> --note \"<feedback>\"")
	}
	id := fs.Args()[0]
	var t store.Task
	if err := postJSON(*serverURL+"/api/tasks/"+id+"/reject", map[string]string{"note": *note}, &t); err != nil {
		return err
	}
	fmt.Printf("Returned %s -> %s\n", t.ID, t.Status)
	return nil
}

func cmdAbort(args []string) error {
	fs := flag.NewFlagSet("abort", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	_ = fs.Parse(args)
	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: factory abort <task-id>")
	}
	id := fs.Args()[0]
	var t store.Task
	if err := postJSON(*serverURL+"/api/tasks/"+id+"/abort", map[string]any{}, &t); err != nil {
		return err
	}
	fmt.Printf("Aborted %s -> %s\n", t.ID, t.Status)
	return nil
}

func cmdRemove(args []string) error {
	fs := flag.NewFlagSet("rm", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	dbPath := fs.String("db", defaultDBPath(), "Fallback SQLite path if daemon is offline")
	_ = fs.Parse(args)
	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: factory rm <task-id>")
	}
	id := fs.Args()[0]

	var resp map[string]any
	if err := deleteJSON(*serverURL+"/api/tasks/"+id, &resp); err == nil {
		fmt.Printf("Removed %s\n", id)
		return nil
	} else if !strings.Contains(err.Error(), "connect") && !strings.Contains(err.Error(), "refused") {
		return err
	}

	// Fallback to local cleanup when daemon is offline.
	s, err := store.Open(*dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	orch := orchestrator.New(s, orchestrator.Config{})
	if err := orch.DeleteTask(id); err != nil {
		return err
	}
	fmt.Printf("Removed %s\n", id)
	return nil
}

func cmdRetry(args []string) error {
	fs := flag.NewFlagSet("retry", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	_ = fs.Parse(args)
	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: factory retry <task-id>")
	}
	id := fs.Args()[0]
	var t store.Task
	if err := postJSON(*serverURL+"/api/tasks/"+id+"/retry", map[string]any{}, &t); err != nil {
		return err
	}
	fmt.Printf("Retrying %s -> %s\n", t.ID, t.Status)
	return nil
}

func cmdPauseResume(args []string, pause bool) error {
	fs := flag.NewFlagSet("toggle", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	_ = fs.Parse(args)
	ep := "/api/resume"
	if pause {
		ep = "/api/pause"
	}
	var out map[string]any
	if err := postJSON(*serverURL+ep, map[string]any{}, &out); err != nil {
		return err
	}
	fmt.Printf("paused=%v\n", out["paused"])
	return nil
}

func cmdDoctor() error {
	cfg, _ := quota.LoadEffectiveConfig(quota.DefaultConfigPath(), "")
	seen := map[string]bool{}
	var vendorBins []string
	for _, stage := range []string{"planning", "building", "static_audit", "live_proof"} {
		r := cfg.Stages[stage]
		for _, v := range []store.AgentVendor{r.Primary.Vendor, r.Fallback.Vendor, r.CrossLabFallback.Vendor} {
			if v == "" {
				continue
			}
			bin := string(v)
			if spec, ok := cfg.Vendors[bin]; ok && spec.Bin != "" {
				bin = spec.Bin
			}
			if !seen[bin] {
				seen[bin] = true
				vendorBins = append(vendorBins, bin)
			}
		}
	}

	bins := append(vendorBins, "agent-browser", "chromium", "ffmpeg", "ffprobe", "gh", "git", "bun")
	allOK := true
	for _, b := range bins {
		path, err := exec.LookPath(b)
		if err != nil {
			fmt.Printf("[FAIL] %-15s missing from PATH\n", b)
			allOK = false
		} else {
			fmt.Printf("[OK]   %-15s %s\n", b, path)
		}
	}

	runner := defaultRunnerScript()
	if _, err := os.Stat(runner); err != nil {
		fmt.Printf("[FAIL] %-15s missing at %s\n", "proof-runner", runner)
		allOK = false
	} else {
		fmt.Printf("[OK]   %-15s %s\n", "proof-runner", runner)
	}

	snap := quota.PollAgyUsage(context.Background())
	if snap.FetchError != "" {
		fmt.Printf("[WARN] %-15s %s\n", "agy usage", snap.FetchError)
	} else {
		fmt.Printf("[OK]   %-15s Gemini 5h=%d%%, Weekly=%d%%\n", "agy usage", snap.GeminiFiveHour, snap.GeminiWeekly)
	}

	if !allOK {
		return fmt.Errorf("one or more required dependencies failed")
	}
	return nil
}

func cmdConfig(args []string) error {
	action := "show"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		rest = args[1:]
	}

	fs := flag.NewFlagSet("config", flag.ExitOnError)
	cfgPath := fs.String("config", quota.DefaultConfigPath(), "Path to stages.yaml")
	repoPath := fs.String("repo", "", "Optional repo path to merge <repo>/.factory/stages.yaml")
	_ = fs.Parse(rest)

	switch action {
	case "init":
		if err := quota.EnsureDefaultConfig(*cfgPath); err != nil {
			return err
		}
		fmt.Printf("Stage config ready at %s\n", *cfgPath)
		return nil
	case "show":
		if err := quota.EnsureDefaultConfig(*cfgPath); err != nil {
			return err
		}
		cfg, err := quota.LoadEffectiveConfig(*cfgPath, *repoPath)
		if err != nil {
			return err
		}
		fmt.Printf("Config file: %s\n", *cfgPath)
		if *repoPath != "" {
			fmt.Printf("Repo override: %s/.factory/stages.yaml (if present)\n", *repoPath)
		}
		fmt.Printf("Quota policy: min_agy_pct=%d%% | max_concurrency=%d | max_fix_loops=%d\n",
			cfg.Quota.MinAgyPct, cfg.Quota.MaxConcurrency, cfg.Quota.MaxFixLoops)
		fmt.Println(strings.Repeat("-", 104))
		fmt.Printf("%-14s %-34s %-28s %-18s\n", "STAGE", "PRIMARY", "FALLBACK", "CROSS-LAB")
		fmt.Println(strings.Repeat("-", 104))
		for _, stage := range []string{"planning", "building", "static_audit", "live_proof"} {
			r := cfg.Stages[stage]
			idle := r.Primary.IdleTimeout
			if idle == "" {
				idle = "4m"
			}
			pri := fmt.Sprintf("%s/%s (%dt/%s/idle %s)", r.Primary.Vendor, r.Primary.Model, r.Primary.MaxTurns, r.Primary.Timeout, idle)
			fb := fmt.Sprintf("%s/%s", r.Fallback.Vendor, r.Fallback.Model)
			cl := "-"
			if r.CrossLabFallback.Vendor != "" {
				cl = fmt.Sprintf("%s/%s", r.CrossLabFallback.Vendor, r.CrossLabFallback.Model)
			}
			fmt.Printf("%-14s %-34s %-28s %-18s\n", stage, pri, fb, cl)
		}
		fmt.Println("\nVENDORS (configured CLI adapters):")
		fmt.Println(strings.Repeat("-", 104))
		fmt.Printf("%-14s %-18s %-14s %-22s %-10s\n", "VENDOR", "BIN", "SCHEMA_MODE", "DEFAULT_MODEL", "INSTALLED")
		fmt.Println(strings.Repeat("-", 104))
		vNames := make([]string, 0, len(cfg.Vendors))
		for k := range cfg.Vendors {
			vNames = append(vNames, k)
		}
		sort.Strings(vNames)
		for _, name := range vNames {
			v := cfg.Vendors[name]
			mode := v.SchemaMode
			if mode == "" {
				mode = "prompt"
			}
			dm := v.DefaultModel
			if dm == "" {
				dm = "-"
			}
			installed := "no"
			if _, err := exec.LookPath(v.Bin); err == nil {
				installed = "yes"
			}
			fmt.Printf("%-14s %-18s %-14s %-22s %-10s\n", name, v.Bin, mode, dm, installed)
		}
		return nil
	default:
		return fmt.Errorf("unknown config subcommand %q (expected show or init)", action)
	}
}

func cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	_ = fs.Parse(args)

	var taskID string
	if len(fs.Args()) > 0 {
		taskID = strings.TrimSpace(fs.Args()[0])
	}

	sseURL := strings.TrimRight(*serverURL, "/") + "/api/events"
	if taskID != "" {
		sseURL += "?task_id=" + taskID
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sseURL, nil)
	if err != nil {
		return err
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		if taskID != "" {
			return watchOfflineLog(taskID)
		}
		return fmt.Errorf("connect to daemon %s: %w", *serverURL, err)
	}
	defer resp.Body.Close()

	fmt.Printf("Watching live events from %s (Ctrl-C to stop)...\n", sseURL)
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	var evType string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event:") {
			evType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") && evType == "task_event" {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			var ev store.Event
			if json.Unmarshal([]byte(raw), &ev) == nil {
				ts := ev.CreatedAt.Local().Format("15:04:05")
				tid := ev.TaskID
				if tid == "" {
					tid = "system"
				}
				fmt.Printf("%s [%-10s] [%-12s] %s\n", ts, tid, ev.Stage, ev.Message)
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return scanner.Err()
}

func watchOfflineLog(taskID string) error {
	home, _ := os.UserHomeDir()
	pattern := filepath.Join(home, ".local", "share", "agent-factory", "logs", taskID+"-*.jsonl")
	matches, _ := filepath.Glob(pattern)
	if len(matches) == 0 {
		return fmt.Errorf("daemon offline and no logs found for %s", taskID)
	}
	sort.Strings(matches)
	latest := matches[len(matches)-1]
	fmt.Printf("Daemon offline; reading latest log %s:\n", latest)
	f, err := os.Open(latest)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if _, formatted, keep := adapters.FormatStreamLine(sc.Text()); keep {
			fmt.Println(formatted)
		}
	}
	return sc.Err()
}

func cmdAttach(args []string) error {
	fs := flag.NewFlagSet("attach", flag.ExitOnError)
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Daemon URL")
	dbPath := fs.String("db", defaultDBPath(), "Fallback SQLite path")
	_ = fs.Parse(args)

	if len(fs.Args()) < 1 {
		return fmt.Errorf("usage: factory attach <task-id>")
	}
	id := fs.Args()[0]

	var wtPath string
	var status store.TaskStatus
	var detail struct {
		Task store.Task `json:"task"`
	}
	if err := getJSON(*serverURL+"/api/tasks/"+id, &detail); err == nil {
		wtPath = detail.Task.WorktreePath
		status = detail.Task.Status
	} else {
		s, err := store.Open(*dbPath)
		if err != nil {
			return err
		}
		defer s.Close()
		t, err := s.GetTask(id)
		if err != nil {
			return err
		}
		wtPath = t.WorktreePath
		status = t.Status
	}

	if wtPath == "" {
		return fmt.Errorf("task %s has no active worktree yet (status: %s)", id, status)
	}
	if _, err := os.Stat(wtPath); err != nil {
		return fmt.Errorf("worktree path missing: %s", wtPath)
	}

	if _, err := exec.LookPath("hc"); err == nil {
		termName := "factory-" + id
		fmt.Printf("Attaching via herdr-core (%s) in %s (detach with Ctrl+\\)...\n", termName, wtPath)
		attachCmd := exec.Command("hc", "attach", termName)
		attachCmd.Stdin = os.Stdin
		attachCmd.Stdout = os.Stdout
		attachCmd.Stderr = os.Stderr
		if attachCmd.Run() == nil {
			return nil
		}
		runCmd := exec.Command("hc", "run", "--name", termName, "--cwd", wtPath)
		runCmd.Stdin = os.Stdin
		runCmd.Stdout = os.Stdout
		runCmd.Stderr = os.Stderr
		if runCmd.Run() == nil {
			return nil
		}
	}

	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}
	fmt.Printf("Opening interactive shell in %s...\n", wtPath)
	sh := exec.Command(shell)
	sh.Dir = wtPath
	sh.Stdin = os.Stdin
	sh.Stdout = os.Stdout
	sh.Stderr = os.Stderr
	return sh.Run()
}

func cmdService(args []string) error {
	action := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = args[0]
		rest = args[1:]
	}

	fs := flag.NewFlagSet("service", flag.ExitOnError)
	port := fs.Int("port", 4310, "Daemon port for systemd service")
	_ = fs.Parse(rest)

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	unitPath := filepath.Join(unitDir, "agent-factory.service")
	const unitName = "agent-factory.service"

	switch action {
	case "install":
		if err := os.MkdirAll(unitDir, 0o755); err != nil {
			return err
		}
		pathEnv := strings.Join([]string{
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".local", "share", "mise", "shims"),
			filepath.Join(home, "go", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			"/usr/local/sbin",
			"/usr/local/bin",
			"/usr/sbin",
			"/usr/bin",
			"/sbin",
			"/bin",
		}, ":")

		unit := fmt.Sprintf(`[Unit]
Description=Agent Factory Autonomous Orchestrator
After=network-online.target

[Service]
Type=simple
ExecStart=%s/.local/bin/factory serve --port %d
Restart=on-failure
RestartSec=3
Environment="HOME=%s"
Environment="PATH=%s"

[Install]
WantedBy=default.target
`, home, *port, home, pathEnv)

		if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
			return err
		}
		fmt.Printf("Installed unit: %s\n", unitPath)
		if err := runSystemctl("daemon-reload"); err != nil {
			return err
		}
		return runSystemctl("enable", "--now", unitName)

	case "uninstall":
		_ = runSystemctl("disable", "--now", unitName)
		if err := os.Remove(unitPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		_ = runSystemctl("daemon-reload")
		fmt.Printf("Removed unit: %s\n", unitPath)
		return nil

	case "start", "stop", "restart":
		return runSystemctl(action, unitName)

	case "status":
		cmd := exec.Command("systemctl", "--user", "status", unitName, "--no-pager")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		err := cmd.Run()
		if err != nil {
			fmt.Printf("(unit file: %s)\n", unitPath)
		}
		return nil

	case "logs":
		cmd := exec.Command("journalctl", "--user", "-u", unitName, "-n", "80", "--no-pager")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()

	default:
		return fmt.Errorf("unknown service action %q (expected install|uninstall|start|stop|restart|status|logs)", action)
	}
}

func runSystemctl(args ...string) error {
	full := append([]string{"--user"}, args...)
	cmd := exec.Command("systemctl", full...)
	out, err := cmd.CombinedOutput()
	if len(out) > 0 {
		fmt.Print(string(out))
	}
	return err
}

func getJSON(url string, out any) error {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.Unmarshal(body, out)
}

func postJSON(url string, payload any, out any) error {
	b, _ := json.Marshal(payload)
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

func deleteJSON(url string, out any) error {
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}
