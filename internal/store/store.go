package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps SQLite persistence and broadcasts live events to subscribers.
type Store struct {
	db   *sql.DB
	mu   sync.RWMutex
	subs map[uint64]chan Event
	seq  uint64
}

// Open opens or initializes the SQLite database at dbPath and applies migrations.
func Open(dbPath string) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("mkdir db dir: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite handles concurrent readers well in WAL mode, while serializing writers in-process avoids SQLITE_BUSY.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := ensureTaskColumns(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate task columns: %w", err)
	}

	return &Store{
		db:   db,
		subs: make(map[uint64]chan Event),
	}, nil
}

func ensureTaskColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(tasks)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	hasDependsOn := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == "depends_on_json" {
			hasDependsOn = true
		}
	}
	if !hasDependsOn {
		if _, err := db.Exec(`ALTER TABLE tasks ADD COLUMN depends_on_json TEXT NOT NULL DEFAULT '[]'`); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Close closes the underlying SQLite connection and subscriber channels.
func (s *Store) Close() error {
	s.mu.Lock()
	for id, ch := range s.subs {
		close(ch)
		delete(s.subs, id)
	}
	s.mu.Unlock()
	return s.db.Close()
}

// Subscribe registers a buffered event stream channel and returns an unsubscribe closure.
func (s *Store) Subscribe() (<-chan Event, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	id := s.seq
	ch := make(chan Event, 64)
	s.subs[id] = ch
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if existing, ok := s.subs[id]; ok {
			close(existing)
			delete(s.subs, id)
		}
	}
}

func (s *Store) broadcast(ev Event) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ch := range s.subs {
		select {
		case ch <- ev:
		default:
			// Drop slow subscriber frames rather than blocking orchestrator progress.
		}
	}
}

func newTaskID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("t-%d", time.Now().UnixNano()%100000)
	}
	return "t-" + hex.EncodeToString(b[:])
}

// CreateTask inserts a new task in INTAKE and emits an intake event.
func (s *Store) CreateTask(in CreateTaskInput) (*Task, error) {
	if strings.TrimSpace(in.Goal) == "" {
		return nil, errors.New("goal is required")
	}
	if strings.TrimSpace(in.RepoPath) == "" {
		return nil, errors.New("repo_path is required")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = summarizeTitle(in.Goal)
	}
	pt := in.ProjectType
	if pt == "" {
		pt = ProjectAuto
	}
	priority := in.Priority
	if priority < 1 || priority > 5 {
		priority = 3
	}
	builder := in.BuilderAgent
	if builder == "" {
		builder = AgentAgy
	}
	auditor := OppositeAgent(builder)
	maxLoops := in.MaxFixLoops
	if maxLoops <= 0 {
		maxLoops = 2
	}

	depsClean := make([]string, 0, len(in.DependsOn))
	for _, d := range in.DependsOn {
		d = strings.TrimSpace(d)
		if d != "" {
			depsClean = append(depsClean, d)
		}
	}
	depsJSONBytes, _ := json.Marshal(depsClean)

	now := time.Now().UTC()
	t := &Task{
		ID:             newTaskID(),
		Title:          title,
		Goal:           strings.TrimSpace(in.Goal),
		RepoPath:       filepath.Clean(in.RepoPath),
		ProjectType:    pt,
		Status:         StatusIntake,
		Priority:       priority,
		BuilderAgent:   builder,
		AuditorAgent:   auditor,
		SpecJSON:       "{}",
		OwnedFilesJSON: "[]",
		DependsOnJSON:  string(depsJSONBytes),
		MaxFixLoops:    maxLoops,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	_, err := s.db.Exec(`
		INSERT INTO tasks (
			id, title, goal, repo_path, project_type, status, priority,
			branch_name, worktree_path, base_branch, head_sha,
			builder_agent, auditor_agent, spec_json, owned_files_json, depends_on_json,
			fix_loops, max_fix_loops, last_failure_hash, last_error,
			pr_url, human_note, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Title, t.Goal, t.RepoPath, string(t.ProjectType), string(t.Status), t.Priority,
		t.BranchName, t.WorktreePath, t.BaseBranch, t.HeadSHA,
		string(t.BuilderAgent), string(t.AuditorAgent), t.SpecJSON, t.OwnedFilesJSON, t.DependsOnJSON,
		t.FixLoops, t.MaxFixLoops, t.LastFailureHash, t.LastError,
		t.PRURL, t.HumanNote, t.CreatedAt, t.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert task: %w", err)
	}

	_ = s.AppendEvent(t.ID, "info", string(StatusIntake), "Task created", "{}")
	return t, nil
}

// OppositeAgent enforces cross-lab vendor separation between Builder and Auditor.
func OppositeAgent(a AgentVendor) AgentVendor {
	if a == AgentGrok {
		return AgentAgy
	}
	return AgentGrok
}

func summarizeTitle(goal string) string {
	line := strings.SplitN(strings.TrimSpace(goal), "\n", 2)[0]
	if len(line) > 72 {
		return line[:69] + "..."
	}
	return line
}

// GetTask fetches a single task by ID.
func (s *Store) GetTask(id string) (*Task, error) {
	row := s.db.QueryRow(`
		SELECT id, title, goal, repo_path, project_type, status, priority,
		       branch_name, worktree_path, base_branch, head_sha,
		       builder_agent, auditor_agent, spec_json, owned_files_json, depends_on_json,
		       fix_loops, max_fix_loops, last_failure_hash, last_error,
		       pr_url, human_note, created_at, updated_at
		FROM tasks WHERE id = ?`, id)
	return scanTask(row)
}

// ListTasks lists tasks ordered by priority desc, created_at asc, optionally filtered by status.
func (s *Store) ListTasks(statuses ...TaskStatus) ([]*Task, error) {
	query := `
		SELECT id, title, goal, repo_path, project_type, status, priority,
		       branch_name, worktree_path, base_branch, head_sha,
		       builder_agent, auditor_agent, spec_json, owned_files_json, depends_on_json,
		       fix_loops, max_fix_loops, last_failure_hash, last_error,
		       pr_url, human_note, created_at, updated_at
		FROM tasks`
	var args []any
	if len(statuses) > 0 {
		placeholders := make([]string, len(statuses))
		for i, st := range statuses {
			placeholders[i] = "?"
			args = append(args, string(st))
		}
		query += " WHERE status IN (" + strings.Join(placeholders, ",") + ")"
	}
	query += " ORDER BY priority DESC, created_at ASC"

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	var out []*Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTask(r rowScanner) (*Task, error) {
	var t Task
	var pt, st, ba, aa string
	err := r.Scan(
		&t.ID, &t.Title, &t.Goal, &t.RepoPath, &pt, &st, &t.Priority,
		&t.BranchName, &t.WorktreePath, &t.BaseBranch, &t.HeadSHA,
		&ba, &aa, &t.SpecJSON, &t.OwnedFilesJSON, &t.DependsOnJSON,
		&t.FixLoops, &t.MaxFixLoops, &t.LastFailureHash, &t.LastError,
		&t.PRURL, &t.HumanNote, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	t.ProjectType = ProjectType(pt)
	t.Status = TaskStatus(st)
	t.BuilderAgent = AgentVendor(ba)
	t.AuditorAgent = AgentVendor(aa)
	return &t, nil
}

// UpdateTask persists changes to an existing task and updates UpdatedAt.
func (s *Store) UpdateTask(t *Task) error {
	t.UpdatedAt = time.Now().UTC()
	_, err := s.db.Exec(`
		UPDATE tasks SET
			title = ?, goal = ?, repo_path = ?, project_type = ?, status = ?, priority = ?,
			branch_name = ?, worktree_path = ?, base_branch = ?, head_sha = ?,
			builder_agent = ?, auditor_agent = ?, spec_json = ?, owned_files_json = ?, depends_on_json = ?,
			fix_loops = ?, max_fix_loops = ?, last_failure_hash = ?, last_error = ?,
			pr_url = ?, human_note = ?, updated_at = ?
		WHERE id = ?`,
		t.Title, t.Goal, t.RepoPath, string(t.ProjectType), string(t.Status), t.Priority,
		t.BranchName, t.WorktreePath, t.BaseBranch, t.HeadSHA,
		string(t.BuilderAgent), string(t.AuditorAgent), t.SpecJSON, t.OwnedFilesJSON, t.DependsOnJSON,
		t.FixLoops, t.MaxFixLoops, t.LastFailureHash, t.LastError,
		t.PRURL, t.HumanNote, t.UpdatedAt, t.ID,
	)
	if err != nil {
		return fmt.Errorf("update task %s: %w", t.ID, err)
	}
	return nil
}

// AreDependenciesMet checks that every parent task ID in depends_on_json is MERGED.
func (s *Store) AreDependenciesMet(t *Task) (bool, string) {
	if t.DependsOnJSON == "" || t.DependsOnJSON == "[]" {
		return true, ""
	}
	var deps []string
	if err := json.Unmarshal([]byte(t.DependsOnJSON), &deps); err != nil || len(deps) == 0 {
		return true, ""
	}
	for _, depID := range deps {
		depID = strings.TrimSpace(depID)
		if depID == "" || depID == t.ID {
			continue
		}
		parent, err := s.GetTask(depID)
		if err != nil || parent.Status != StatusMerged {
			return false, depID
		}
	}
	return true, ""
}

// Transition validates and records a status transition with an audit event.
func (s *Store) Transition(t *Task, next TaskStatus, msg string) error {
	if !IsValidTransition(t.Status, next) {
		return fmt.Errorf("invalid transition %s -> %s", t.Status, next)
	}
	prev := t.Status
	t.Status = next
	if err := s.UpdateTask(t); err != nil {
		return err
	}
	_ = s.AppendEvent(t.ID, "info", string(next), fmt.Sprintf("%s -> %s: %s", prev, next, msg), "{}")
	return nil
}

// IsValidTransition enforces the allowed state machine edges.
func IsValidTransition(from, to TaskStatus) bool {
	if from == to {
		return true
	}
	allowed := map[TaskStatus][]TaskStatus{
		StatusIntake:      {StatusPlanning, StatusCancelled, StatusBlocked},
		StatusPlanning:    {StatusReady, StatusBlocked, StatusCancelled},
		StatusReady:       {StatusBuilding, StatusCancelled, StatusBlocked},
		StatusBuilding:    {StatusVerifying, StatusBlocked, StatusCancelled},
		StatusVerifying:   {StatusStaticAudit, StatusBuilding, StatusBlocked, StatusCancelled},
		StatusStaticAudit: {StatusLiveProof, StatusBuilding, StatusBlocked, StatusCancelled},
		StatusLiveProof:   {StatusHumanGate, StatusBuilding, StatusBlocked, StatusCancelled},
		StatusHumanGate:   {StatusMerged, StatusBuilding, StatusCancelled},
		StatusBlocked:     {StatusReady, StatusBuilding, StatusPlanning, StatusCancelled},
	}
	for _, candidate := range allowed[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

// RecordRun logs an execution attempt for a task stage.
func (s *Store) RecordRun(r TaskRun) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO task_runs (task_id, stage, agent, model, exit_code, duration_ms, summary, raw_output_path, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.TaskID, r.Stage, r.Agent, r.Model, r.ExitCode, r.DurationMS, r.Summary, r.RawOutputPath, r.CreatedAt,
	)
	return err
}

// ListRuns returns recent runs for a task.
func (s *Store) ListRuns(taskID string) ([]TaskRun, error) {
	rows, err := s.db.Query(`
		SELECT id, task_id, stage, agent, model, exit_code, duration_ms, summary, raw_output_path, created_at
		FROM task_runs WHERE task_id = ? ORDER BY id DESC LIMIT 50`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskRun
	for rows.Next() {
		var r TaskRun
		if err := rows.Scan(&r.ID, &r.TaskID, &r.Stage, &r.Agent, &r.Model, &r.ExitCode, &r.DurationMS, &r.Summary, &r.RawOutputPath, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AppendEvent persists a structured event and fans it out to live SSE subscribers.
func (s *Store) AppendEvent(taskID, level, stage, message, payloadJSON string) error {
	if payloadJSON == "" {
		payloadJSON = "{}"
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`
		INSERT INTO events (task_id, level, stage, message, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		taskID, level, stage, message, payloadJSON, now,
	)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	s.broadcast(Event{
		ID:          id,
		TaskID:      taskID,
		Level:       level,
		Stage:       stage,
		Message:     message,
		PayloadJSON: payloadJSON,
		CreatedAt:   now,
	})
	return nil
}

// ListEvents returns the most recent events, optionally scoped to a task.
func (s *Store) ListEvents(taskID string, limit int) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var (
		rows *sql.Rows
		err  error
	)
	if taskID != "" {
		rows, err = s.db.Query(`
			SELECT id, task_id, level, stage, message, payload_json, created_at
			FROM events WHERE task_id = ? ORDER BY id DESC LIMIT ?`, taskID, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT id, task_id, level, stage, message, payload_json, created_at
			FROM events ORDER BY id DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.TaskID, &e.Level, &e.Stage, &e.Message, &e.PayloadJSON, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SaveEvidence stores or updates the verified evidence manifest for a task.
func (s *Store) SaveEvidence(rec EvidenceRecord) error {
	if rec.VerifiedAt.IsZero() {
		rec.VerifiedAt = time.Now().UTC()
	}
	verifiedInt := 0
	if rec.Verified {
		verifiedInt = 1
	}
	_, err := s.db.Exec(`
		INSERT INTO evidence (task_id, commit_sha, manifest_json, verified, verified_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET
			commit_sha = excluded.commit_sha,
			manifest_json = excluded.manifest_json,
			verified = excluded.verified,
			verified_at = excluded.verified_at`,
		rec.TaskID, rec.CommitSHA, rec.ManifestJSON, verifiedInt, rec.VerifiedAt,
	)
	return err
}

// GetEvidence retrieves the stored evidence record for a task.
func (s *Store) GetEvidence(taskID string) (*EvidenceRecord, error) {
	row := s.db.QueryRow(`
		SELECT task_id, commit_sha, manifest_json, verified, verified_at
		FROM evidence WHERE task_id = ?`, taskID)
	var rec EvidenceRecord
	var v int
	if err := row.Scan(&rec.TaskID, &rec.CommitSHA, &rec.ManifestJSON, &v, &rec.VerifiedAt); err != nil {
		return nil, err
	}
	rec.Verified = v == 1
	return &rec, nil
}

// SetKV stores a string setting in kv_state.
func (s *Store) SetKV(key, val string) error {
	_, err := s.db.Exec(`
		INSERT INTO kv_state (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, val, time.Now().UTC(),
	)
	return err
}

// GetKV reads a string setting from kv_state; returns empty string and nil if absent.
func (s *Store) GetKV(key string) (string, error) {
	var val string
	err := s.db.QueryRow(`SELECT value FROM kv_state WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

// IsPaused returns whether the orchestrator dispatch loop is globally paused.
func (s *Store) IsPaused() (bool, error) {
	v, err := s.GetKV("paused")
	if err != nil {
		return false, err
	}
	return v == "true", nil
}

// SetPaused updates the global pause flag.
func (s *Store) SetPaused(paused bool) error {
	val := "false"
	if paused {
		val = "true"
	}
	if err := s.SetKV("paused", val); err != nil {
		return err
	}
	msg := "Orchestrator resumed"
	if paused {
		msg = "Orchestrator paused"
	}
	_ = s.AppendEvent("", "warn", "SYSTEM", msg, "{}")
	return nil
}
