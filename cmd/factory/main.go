package main

import (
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
	case "approve":
		err = cmdApprove(args)
	case "reject":
		err = cmdReject(args)
	case "abort":
		err = cmdAbort(args)
	case "retry":
		err = cmdRetry(args)
	case "pause":
		err = cmdPauseResume(args, true)
	case "resume":
		err = cmdPauseResume(args, false)
	case "config":
		err = cmdConfig(args)
	case "doctor":
		err = cmdDoctor()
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
  factory serve [--port 4310] [--db <path>] [--config <path>] [--concurrency 2] [--min-quota 20]
  factory add "<goal>" --repo <path> [--title "..."] [--type auto|web|api|cli] [--priority 3] [--builder agy|grok]
  factory status
  factory inspect <task-id>
  factory approve <task-id>
  factory reject <task-id> --note "<feedback>"
  factory retry <task-id>
  factory abort <task-id>
  factory pause | resume
  factory config [show|init] [--config <path>] [--repo <path>]
  factory doctor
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
	repo := fs.String("repo", "", "Repository directory path")
	title := fs.String("title", "", "Optional short card title")
	ptype := fs.String("type", "auto", "Project type: auto|web|api|cli")
	priority := fs.Int("priority", 3, "Priority 1-5")
	builder := fs.String("builder", "agy", "Primary builder: agy|grok")
	serverURL := fs.String("server", "http://127.0.0.1:4310", "Running daemon URL")
	dbPath := fs.String("db", defaultDBPath(), "Fallback SQLite path if daemon is offline")
	_ = fs.Parse(args)

	goal := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if goal == "" || strings.TrimSpace(*repo) == "" {
		return fmt.Errorf("usage: factory add \"<goal>\" --repo <path>")
	}
	absRepo, err := filepath.Abs(*repo)
	if err != nil {
		return err
	}

	payload := map[string]any{
		"title":         *title,
		"goal":          goal,
		"repo_path":     absRepo,
		"project_type":  *ptype,
		"priority":      *priority,
		"builder_agent": *builder,
	}
	var respTask store.Task
	if err := postJSON(*serverURL+"/api/tasks", payload, &respTask); err == nil {
		fmt.Printf("Created %s [%s] (%s)\n", respTask.ID, respTask.Status, respTask.Title)
		return nil
	}

	// Fallback to direct SQLite insert if daemon is not running yet.
	s, err := store.Open(*dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	t, err := s.CreateTask(store.CreateTaskInput{
		Title:        *title,
		Goal:         goal,
		RepoPath:     absRepo,
		ProjectType:  store.ProjectType(*ptype),
		Priority:     *priority,
		BuilderAgent: store.AgentVendor(*builder),
	})
	if err != nil {
		return err
	}
	fmt.Printf("Created %s [%s] (queued in SQLite; start daemon with `factory serve`)\n", t.ID, t.Status)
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
	fmt.Println(strings.Repeat("-", 78))
	for _, t := range tasks {
		fmt.Printf("%-10s %-13s %-8s %s\n", t.ID, t.Status, t.BuilderAgent+"->"+t.AuditorAgent, t.Title)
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
	b, _ := json.MarshalIndent(map[string]any{"task": t, "evidence": ev}, "", "  ")
	fmt.Println(string(b))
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
