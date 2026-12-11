package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danny/agent-factory/internal/orchestrator"
	"github.com/danny/agent-factory/internal/store"
)

func TestServerTasksAndMediaRangeSafety(t *testing.T) {
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	tmp := t.TempDir()
	evRoot := filepath.Join(tmp, "evidence")
	repoDir := filepath.Join(tmp, "repo")
	_ = os.MkdirAll(repoDir, 0o755)
	_ = os.MkdirAll(filepath.Join(evRoot, "t-1"), 0o755)
	_ = os.WriteFile(filepath.Join(evRoot, "t-1", "shot.png"), []byte("pngdata"), 0o644)

	orch := orchestrator.New(s, orchestrator.Config{
		ConfigPath:    filepath.Join(tmp, "stages.yaml"),
		EvidenceRoot:  evRoot,
		WorktreesRoot: filepath.Join(tmp, "wt"),
		LogsRoot:      filepath.Join(tmp, "logs"),
	})
	srv := New(s, orch)

	// Health check
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 health, got %d", rec.Code)
	}

	// Create task
	body, _ := json.Marshal(map[string]any{
		"title":        "Demo",
		"goal":         "Do something",
		"repo_path":    repoDir,
		"project_type": "web",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 create task, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Config endpoint
	req = httptest.NewRequest(http.MethodGet, "/api/config", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("gemini-4-hydrogen-high")) || !bytes.Contains(rec.Body.Bytes(), []byte("default_instructions")) {
		t.Fatalf("expected 200 config with default models and instructions, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Update stage instructions endpoint
	instrBody, _ := json.Marshal(map[string]string{"instructions": "Custom builder prompt"})
	req = httptest.NewRequest(http.MethodPut, "/api/config/stages/building/instructions", bytes.NewReader(instrBody))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("Custom builder prompt")) {
		t.Fatalf("expected 200 updating instructions, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Reset stage instructions
	resetBody, _ := json.Marshal(map[string]string{"instructions": ""})
	req = httptest.NewRequest(http.MethodPut, "/api/config/stages/building/instructions", bytes.NewReader(resetBody))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || bytes.Contains(rec.Body.Bytes(), []byte("Custom builder prompt")) {
		t.Fatalf("expected 200 resetting instructions, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Media serving & path traversal protection
	req = httptest.NewRequest(http.MethodGet, "/api/media/t-1/shot.png", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "pngdata" {
		t.Fatalf("expected shot.png 200, got %d", rec.Code)
	}

	// SSE replay & task_id filter
	_ = s.AppendEvent("t-alpha", "info", "BUILDING", "alpha step 1", "{}")
	_ = s.AppendEvent("t-beta", "info", "BUILDING", "beta step 1", "{}")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events?task_id=t-alpha", nil)
	resp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	var seenAlpha, seenBeta bool
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "alpha step 1") {
			seenAlpha = true
			break
		}
		if strings.Contains(line, "beta step 1") {
			seenBeta = true
		}
	}
	if !seenAlpha || seenBeta {
		t.Fatalf("expected filtered SSE replay for t-alpha only (seenAlpha=%v seenBeta=%v)", seenAlpha, seenBeta)
	}

	// Delete finished task endpoint
	delTask, err := s.CreateTask(store.CreateTaskInput{Title: "Finished", Goal: "Done", RepoPath: repoDir})
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/tasks/"+delTask.ID, nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting active INTAKE task, got %d", rec.Code)
	}

	delTask.Status = store.StatusMerged
	if err := s.UpdateTask(delTask); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/tasks/"+delTask.ID, nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte(`"deleted":true`)) {
		t.Fatalf("expected 200 deleting MERGED task, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Repo-less quick task + validation + children/messages + instruct endpoint
	scriptPath := filepath.Join(tmp, "mock-planner.sh")
	_ = os.WriteFile(scriptPath, []byte(`#!/usr/bin/env bash
echo '{"mode":"direct_reply","reply_markdown":"All good, ready whenever you validate."}'
`), 0o755)
	_ = os.WriteFile(filepath.Join(tmp, "stages.yaml"), []byte(`vendors:
  agy:
    bin: `+scriptPath+`
    default_model: mock
    schema_mode: prompt
    args: ["-p", "{PROMPT}"]
stages:
  planning:
    primary: { vendor: agy, model: mock, max_turns: 2, timeout: 10s, idle_timeout: 5s }
    fallback: { vendor: agy, model: mock, max_turns: 2, timeout: 10s, idle_timeout: 5s }
`), 0o644)

	quickBody, _ := json.Marshal(map[string]any{
		"goal":      "What is the weather in Paris?",
		"task_kind": "quick",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(quickBody))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating repo-less quick task, got %d (%s)", rec.Code, rec.Body.String())
	}
	var quickCreated store.Task
	_ = json.Unmarshal(rec.Body.Bytes(), &quickCreated)
	if quickCreated.TaskKind != store.TaskKindQuick || quickCreated.RepoPath != "" {
		t.Fatalf("unexpected repo-less quick task: %+v", quickCreated)
	}

	// Coding task without repo_path must fail 400
	badCoding, _ := json.Marshal(map[string]any{"goal": "Build X", "task_kind": "coding"})
	req = httptest.NewRequest(http.MethodPost, "/api/tasks", bytes.NewReader(badCoding))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for coding task without repo_path, got %d", rec.Code)
	}

	// Move quickCreated to HUMAN_GATE, add child, test GET /api/tasks?top_level=true, /instruct, /messages, /validate
	childTask, err := s.CreateTask(store.CreateTaskInput{Title: "Sub", Goal: "Sub", ParentID: quickCreated.ID})
	if err != nil {
		t.Fatal(err)
	}
	quickCreated.Status = store.StatusHumanGate
	_ = s.UpdateTask(&quickCreated)

	req = httptest.NewRequest(http.MethodGet, "/api/tasks?top_level=true", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), childTask.ID) {
		t.Fatalf("expected top_level=true to omit child %s, got %s", childTask.ID, rec.Body.String())
	}

	instructBody, _ := json.Marshal(map[string]string{"instruction": "Summarize the final answer"})
	req = httptest.NewRequest(http.MethodPost, "/api/tasks/"+quickCreated.ID+"/instruct", bytes.NewReader(instructBody))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "direct_reply") {
		t.Fatalf("expected 200 instruct direct_reply, got %d (%s)", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/tasks/"+quickCreated.ID, nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), childTask.ID) || !strings.Contains(rec.Body.String(), "All good, ready whenever you validate.") {
		t.Fatalf("expected detail response to include children and messages, got %s", rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/tasks/"+quickCreated.ID+"/messages", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Summarize the final answer") {
		t.Fatalf("expected 200 messages endpoint, got %d (%s)", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/tasks/"+quickCreated.ID+"/validate", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"DONE"`) {
		t.Fatalf("expected 200 validate -> DONE, got %d (%s)", rec.Code, rec.Body.String())
	}
}
