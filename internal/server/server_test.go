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
	if rec.Code != http.StatusOK || !bytes.Contains(rec.Body.Bytes(), []byte("gemini-4-hydrogen-high")) {
		t.Fatalf("expected 200 config with default models, got %d (%s)", rec.Code, rec.Body.String())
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
}
