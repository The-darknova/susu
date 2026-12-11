package server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danny/agent-factory/internal/adapters"
	"github.com/danny/agent-factory/internal/orchestrator"
	"github.com/danny/agent-factory/internal/quota"
	"github.com/danny/agent-factory/internal/store"
	"github.com/danny/agent-factory/internal/worktree"
)

// Server exposes the REST/SSE API and embedded Web Board UI.
type Server struct {
	store *store.Store
	orch  *orchestrator.Orchestrator
	mux   *http.ServeMux
}

// New constructs an HTTP Server wired to store and orchestrator.
func New(s *store.Store, o *orchestrator.Orchestrator) *Server {
	srv := &Server{
		store: s,
		orch:  o,
		mux:   http.NewServeMux(),
	}
	srv.registerRoutes()
	return srv
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/quota", s.handleQuota)
	s.mux.HandleFunc("GET /api/config", s.handleConfig)
	s.mux.HandleFunc("PUT /api/config/stages/{stage}/instructions", s.handleUpdateStageInstructions)
	s.mux.HandleFunc("POST /api/pause", s.handlePause)
	s.mux.HandleFunc("POST /api/resume", s.handleResume)
	s.mux.HandleFunc("GET /api/events", s.handleSSE)
	s.mux.HandleFunc("GET /api/events/recent", s.handleRecentEvents)

	s.mux.HandleFunc("GET /api/tasks", s.handleListTasks)
	s.mux.HandleFunc("POST /api/tasks", s.handleCreateTask)
	s.mux.HandleFunc("GET /api/tasks/{id}", s.handleGetTask)
	s.mux.HandleFunc("DELETE /api/tasks/{id}", s.handleDeleteTask)
	s.mux.HandleFunc("GET /api/tasks/{id}/diff", s.handleGetDiff)
	s.mux.HandleFunc("GET /api/tasks/{id}/evidence", s.handleGetEvidence)
	s.mux.HandleFunc("GET /api/tasks/{id}/messages", s.handleGetMessages)
	s.mux.HandleFunc("POST /api/tasks/{id}/validate", s.handleValidate)
	s.mux.HandleFunc("POST /api/tasks/{id}/instruct", s.handleInstruct)
	s.mux.HandleFunc("POST /api/tasks/{id}/approve", s.handleApprove)
	s.mux.HandleFunc("POST /api/tasks/{id}/reject", s.handleReject)
	s.mux.HandleFunc("POST /api/tasks/{id}/abort", s.handleAbort)
	s.mux.HandleFunc("POST /api/tasks/{id}/retry", s.handleRetry)

	s.mux.HandleFunc("GET /api/media/{taskId}/{file}", s.handleMedia)

	sub, err := fs.Sub(webDist, "dist")
	if err == nil {
		fileSrv := http.FileServer(http.FS(sub))
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.NotFound(w, r)
				return
			}
			// Serve SPA index.html for client-side routes when asset does not exist.
			cleanPath := strings.TrimPrefix(filepath.Clean(r.URL.Path), "/")
			if cleanPath == "" || cleanPath == "." {
				cleanPath = "index.html"
			}
			if _, statErr := fs.Stat(sub, cleanPath); statErr != nil {
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/"
				fileSrv.ServeHTTP(w, r2)
				return
			}
			fileSrv.ServeHTTP(w, r)
		})
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	paused, _ := s.store.IsPaused()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"paused":         paused,
		"active_workers": s.orch.ActiveCount(),
		"time":           time.Now().UTC(),
	})
}

func (s *Server) handleQuota(w http.ResponseWriter, r *http.Request) {
	paused, _ := s.store.IsPaused()
	snap := s.orch.QuotaSnapshot(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"paused":         paused,
		"active_workers": s.orch.ActiveCount(),
		"quota":          snap,
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	repo := r.URL.Query().Get("repo")
	cfgPath, cfg := s.orch.EffectiveConfig(repo)
	writeJSON(w, http.StatusOK, map[string]any{
		"path":                 cfgPath,
		"config":               cfg,
		"default_instructions": quota.AllDefaultStageInstructions(),
	})
}

func (s *Server) handleUpdateStageInstructions(w http.ResponseWriter, r *http.Request) {
	stage := r.PathValue("stage")
	var body struct {
		Instructions string `json:"instructions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.orch.UpdateStageInstructions(stage, body.Instructions); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cfgPath, cfg := s.orch.EffectiveConfig("")
	writeJSON(w, http.StatusOK, map[string]any{
		"path":                 cfgPath,
		"config":               cfg,
		"default_instructions": quota.AllDefaultStageInstructions(),
	})
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	if err := s.store.SetPaused(true); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"paused": true})
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	if err := s.store.SetPaused(false); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	s.orch.Wake()
	writeJSON(w, http.StatusOK, map[string]any{"paused": false})
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	var (
		tasks []*store.Task
		err   error
	)
	if r.URL.Query().Get("top_level") == "true" {
		tasks, err = s.store.ListTopLevelTasks()
	} else {
		tasks, err = s.store.ListTasks()
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if tasks == nil {
		tasks = []*store.Task{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

type createTaskBody struct {
	Title          string            `json:"title"`
	Goal           string            `json:"goal"`
	RepoPath       string            `json:"repo_path"`
	TaskKind       store.TaskKind    `json:"task_kind"`
	ProjectType    store.ProjectType `json:"project_type"`
	NeedsAudit     *bool             `json:"needs_audit"`
	Priority       int               `json:"priority"`
	BuilderAgent   store.AgentVendor `json:"builder_agent"`
	MaxFixLoops    int               `json:"max_fix_loops"`
	DependsOn      []string          `json:"depends_on"`
	TimeoutProfile string            `json:"timeout_profile"`
	IssueRef       string            `json:"issue_ref"`
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var body createTaskBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	trimmedRepo := strings.TrimSpace(body.RepoPath)
	if trimmedRepo != "" {
		if info, err := os.Stat(trimmedRepo); err != nil || !info.IsDir() {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("repo_path must be an existing directory: %s", body.RepoPath))
			return
		}
	} else if body.TaskKind == store.TaskKindCoding {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("repo_path is required when task_kind is coding"))
		return
	}
	t, err := s.store.CreateTask(store.CreateTaskInput{
		Title:          body.Title,
		Goal:           body.Goal,
		RepoPath:       trimmedRepo,
		TaskKind:       body.TaskKind,
		ProjectType:    body.ProjectType,
		NeedsAudit:     body.NeedsAudit,
		Priority:       body.Priority,
		BuilderAgent:   body.BuilderAgent,
		MaxFixLoops:    body.MaxFixLoops,
		DependsOn:      body.DependsOn,
		TimeoutProfile: body.TimeoutProfile,
		IssueRef:       body.IssueRef,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.orch.Wake()
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.store.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	runs, _ := s.store.ListRuns(id)
	for i := range runs {
		if runs[i].TotalTokens == 0 && runs[i].RawOutputPath != "" {
			if u := adapters.ExtractTokenUsageFromFile(runs[i].RawOutputPath); u.TotalTokens > 0 {
				runs[i].InputTokens = u.InputTokens
				runs[i].OutputTokens = u.OutputTokens
				runs[i].CacheReadTokens = u.CacheReadTokens
				runs[i].TotalTokens = u.TotalTokens
			}
		}
	}
	events, _ := s.store.ListEvents(id, 100)
	ev, _ := s.store.GetEvidence(id)
	children, _ := s.store.ListChildTasks(id)
	if children == nil {
		children = []*store.Task{}
	}
	messages, _ := s.store.ListTaskMessages(id)
	if messages == nil {
		messages = []store.TaskMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task":     t,
		"runs":     runs,
		"events":   events,
		"evidence": ev,
		"children": children,
		"messages": messages,
	})
}

func (s *Server) handleGetDiff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.store.GetTask(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	if t.WorktreePath == "" {
		writeJSON(w, http.StatusOK, map[string]any{"diff": ""})
		return
	}
	diff, err := worktree.Diff(t.WorktreePath, t.BaseBranch)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"diff": diff})
}

func (s *Server) handleGetEvidence(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ev, err := s.store.GetEvidence(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var manifest any
	_ = json.Unmarshal([]byte(ev.ManifestJSON), &manifest)
	writeJSON(w, http.StatusOK, map[string]any{
		"record":   ev,
		"manifest": manifest,
	})
}

func (s *Server) handleGetMessages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.store.GetTask(id); err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	messages, err := s.store.ListTaskMessages(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if messages == nil {
		messages = []store.TaskMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": messages})
}

func (s *Server) handleValidate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.orch.ValidateTask(id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleInstruct(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Instruction string `json:"instruction"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.Instruction) == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("instruction is required"))
		return
	}
	res, err := s.orch.InstructTask(r.Context(), id, body.Instruction)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.orch.ApproveTask(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleReject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.Note) == "" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("rejection note is required"))
		return
	}
	t, err := s.orch.RejectTask(id, body.Note)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleAbort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.orch.AbortTask(id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.orch.DeleteTask(id); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleRetry(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t, err := s.orch.RetryTask(id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleRecentEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.store.ListEvents(r.URL.Query().Get("task_id"), 100)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	taskFilter := strings.TrimSpace(r.URL.Query().Get("task_id"))
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// Subscribe before replaying history so no events are missed between replay and live stream.
	ch, unsub := s.store.Subscribe()
	defer unsub()

	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()

	_, _ = fmt.Fprintf(w, "event: ready\ndata: {}\n\n")
	var maxReplayedID int64
	if hist, err := s.store.ListEvents(taskFilter, 40); err == nil {
		// ListEvents returns newest first; replay oldest -> newest.
		for i := len(hist) - 1; i >= 0; i-- {
			ev := hist[i]
			if ev.ID > maxReplayedID {
				maxReplayedID = ev.ID
			}
			b, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "event: task_event\ndata: %s\n\n", string(b))
		}
	}
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			if ev.ID <= maxReplayedID {
				continue
			}
			if taskFilter != "" && ev.TaskID != taskFilter {
				continue
			}
			b, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "event: task_event\ndata: %s\n\n", string(b))
			flusher.Flush()
		}
	}
}

// handleMedia serves captured .mp4 videos and .png screenshots using http.ServeFile
// so browser HTTP Range requests work properly for video seeking.
func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	taskID := filepath.Base(r.PathValue("taskId"))
	fileName := filepath.Base(r.PathValue("file"))
	if taskID == "" || fileName == "" || strings.Contains(taskID, "..") || strings.Contains(fileName, "..") {
		http.Error(w, "invalid media path", http.StatusBadRequest)
		return
	}
	evDir := s.orch.EvidenceDir(taskID)
	target := filepath.Join(evDir, fileName)
	absTarget, err := filepath.Abs(target)
	absDir, dirErr := filepath.Abs(evDir)
	if err != nil || dirErr != nil || !strings.HasPrefix(absTarget, absDir+string(filepath.Separator)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if _, err := os.Stat(absTarget); err != nil {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, absTarget)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{"error": err.Error()})
}
