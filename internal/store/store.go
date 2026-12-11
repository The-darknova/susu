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
	if err := ensureTaskRunColumns(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate task_runs columns: %w", err)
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
	existing := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	migrations := []struct {
		col string
		ddl string
	}{
		{"task_kind", `ALTER TABLE tasks ADD COLUMN task_kind TEXT NOT NULL DEFAULT 'auto'`},
		{"sub_stage", `ALTER TABLE tasks ADD COLUMN sub_stage TEXT NOT NULL DEFAULT ''`},
		{"needs_audit", `ALTER TABLE tasks ADD COLUMN needs_audit INTEGER NOT NULL DEFAULT 1`},
		{"result_markdown", `ALTER TABLE tasks ADD COLUMN result_markdown TEXT NOT NULL DEFAULT ''`},
		{"depends_on_json", `ALTER TABLE tasks ADD COLUMN depends_on_json TEXT NOT NULL DEFAULT '[]'`},
		{"parent_id", `ALTER TABLE tasks ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`},
		{"timeout_profile", `ALTER TABLE tasks ADD COLUMN timeout_profile TEXT NOT NULL DEFAULT 'standard'`},
		{"issue_ref", `ALTER TABLE tasks ADD COLUMN issue_ref TEXT NOT NULL DEFAULT ''`},
		{"issue_claimed", `ALTER TABLE tasks ADD COLUMN issue_claimed INTEGER NOT NULL DEFAULT 0`},
	}
	taskKindAdded := false
	for _, m := range migrations {
		if !existing[m.col] {
			if _, err := db.Exec(m.ddl); err != nil {
				return err
			}
			if m.col == "task_kind" {
				taskKindAdded = true
			}
		}
	}
	if taskKindAdded {
		if _, err := db.Exec(`UPDATE tasks SET task_kind = 'coding' WHERE task_kind = 'auto' AND repo_path != '' AND status != 'INTAKE'`); err != nil {
			return err
		}
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_tasks_parent_id ON tasks(parent_id)`); err != nil {
		return err
	}
	return nil
}

func ensureTaskRunColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(task_runs)`)
	if err != nil {
		return err
	}
	existing := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, col := range []string{"input_tokens", "output_tokens", "cache_read_tokens", "total_tokens"} {
		if !existing[col] {
			if _, err := db.Exec(fmt.Sprintf(`ALTER TABLE task_runs ADD COLUMN %s INTEGER NOT NULL DEFAULT 0`, col)); err != nil {
				return err
			}
		}
	}
	return nil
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
	repoPath := strings.TrimSpace(in.RepoPath)
	if repoPath != "" {
		repoPath = filepath.Clean(repoPath)
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = summarizeTitle(in.Goal)
	}
	pt := in.ProjectType
	if pt == "" {
		pt = ProjectAuto
	}
	tk := TaskKind(strings.ToLower(strings.TrimSpace(string(in.TaskKind))))
	switch tk {
	case TaskKindQuick, TaskKindResearch, TaskKindDocs, TaskKindSystemOps, TaskKindCoding:
	default:
		tk = TaskKindAuto
	}
	if tk == TaskKindAuto && pt != ProjectAuto {
		tk = TaskKindCoding
	}
	needsAudit := true
	if in.NeedsAudit != nil {
		needsAudit = *in.NeedsAudit
	} else if tk == TaskKindQuick {
		needsAudit = false
	}

	priority := in.Priority
	if priority <= 0 {
		priority = 3
	} else if priority > 100 {
		priority = 100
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
	profile := strings.ToLower(strings.TrimSpace(in.TimeoutProfile))
	switch profile {
	case "extended", "unlimited":
	default:
		profile = "standard"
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
		RepoPath:       repoPath,
		TaskKind:       tk,
		ProjectType:    pt,
		Status:         StatusIntake,
		SubStage:       strings.TrimSpace(in.SubStage),
		NeedsAudit:     needsAudit,
		Priority:       priority,
		BuilderAgent:   builder,
		AuditorAgent:   auditor,
		SpecJSON:       "{}",
		OwnedFilesJSON: "[]",
		DependsOnJSON:  string(depsJSONBytes),
		ParentID:       strings.TrimSpace(in.ParentID),
		TimeoutProfile: profile,
		MaxFixLoops:    maxLoops,
		IssueRef:       strings.TrimSpace(in.IssueRef),
		IssueClaimed:   in.IssueClaimed,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	needsAuditInt := 0
	if t.NeedsAudit {
		needsAuditInt = 1
	}
	issueClaimedInt := 0
	if t.IssueClaimed {
		issueClaimedInt = 1
	}

	_, err := s.db.Exec(`
		INSERT INTO tasks (
			id, title, goal, repo_path, task_kind, project_type, status, sub_stage, needs_audit, result_markdown, priority,
			branch_name, worktree_path, base_branch, head_sha,
			builder_agent, auditor_agent, spec_json, owned_files_json, depends_on_json, parent_id, timeout_profile,
			fix_loops, max_fix_loops, last_failure_hash, last_error,
			pr_url, human_note, issue_ref, issue_claimed, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Title, t.Goal, t.RepoPath, string(t.TaskKind), string(t.ProjectType), string(t.Status), t.SubStage, needsAuditInt, t.ResultMarkdown, t.Priority,
		t.BranchName, t.WorktreePath, t.BaseBranch, t.HeadSHA,
		string(t.BuilderAgent), string(t.AuditorAgent), t.SpecJSON, t.OwnedFilesJSON, t.DependsOnJSON, t.ParentID, t.TimeoutProfile,
		t.FixLoops, t.MaxFixLoops, t.LastFailureHash, t.LastError,
		t.PRURL, t.HumanNote, t.IssueRef, issueClaimedInt, t.CreatedAt, t.UpdatedAt,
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

const selectTaskColumns = `
	id, title, goal, repo_path, task_kind, project_type, status, sub_stage, needs_audit, result_markdown, priority,
	branch_name, worktree_path, base_branch, head_sha,
	builder_agent, auditor_agent, spec_json, owned_files_json, depends_on_json, parent_id, timeout_profile,
	fix_loops, max_fix_loops, last_failure_hash, last_error,
	pr_url, human_note, issue_ref, issue_claimed, created_at, updated_at`

// GetTask fetches a single task by ID.
func (s *Store) GetTask(id string) (*Task, error) {
	row := s.db.QueryRow(`SELECT `+selectTaskColumns+` FROM tasks WHERE id = ?`, id)
	return scanTask(row)
}

// ListTasks lists tasks ordered by priority desc, created_at asc, optionally filtered by status.
func (s *Store) ListTasks(statuses ...TaskStatus) ([]*Task, error) {
	return s.queryTasks(false, "", statuses...)
}

// ListTopLevelTasks lists tasks with empty parent_id ordered by priority desc, created_at asc.
func (s *Store) ListTopLevelTasks(statuses ...TaskStatus) ([]*Task, error) {
	return s.queryTasks(true, "", statuses...)
}

// ListChildTasks lists all subtasks belonging to parentID ordered by priority desc, created_at asc.
func (s *Store) ListChildTasks(parentID string) ([]*Task, error) {
	if strings.TrimSpace(parentID) == "" {
		return nil, nil
	}
	return s.queryTasks(false, parentID)
}

func (s *Store) queryTasks(topLevelOnly bool, parentID string, statuses ...TaskStatus) ([]*Task, error) {
	query := `SELECT ` + selectTaskColumns + ` FROM tasks`
	var where []string
	var args []any
	if topLevelOnly {
		where = append(where, "parent_id = ''")
	} else if parentID != "" {
		where = append(where, "parent_id = ?")
		args = append(args, parentID)
	}
	if len(statuses) > 0 {
		placeholders := make([]string, len(statuses))
		for i, st := range statuses {
			placeholders[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, "status IN ("+strings.Join(placeholders, ",")+")")
	}
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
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
	var tk, pt, st, ba, aa string
	var needsAuditInt, issueClaimedInt int
	err := r.Scan(
		&t.ID, &t.Title, &t.Goal, &t.RepoPath, &tk, &pt, &st, &t.SubStage, &needsAuditInt, &t.ResultMarkdown, &t.Priority,
		&t.BranchName, &t.WorktreePath, &t.BaseBranch, &t.HeadSHA,
		&ba, &aa, &t.SpecJSON, &t.OwnedFilesJSON, &t.DependsOnJSON, &t.ParentID, &t.TimeoutProfile,
		&t.FixLoops, &t.MaxFixLoops, &t.LastFailureHash, &t.LastError,
		&t.PRURL, &t.HumanNote, &t.IssueRef, &issueClaimedInt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	t.TaskKind = TaskKind(tk)
	if t.TaskKind == "" {
		t.TaskKind = TaskKindAuto
	}
	t.ProjectType = ProjectType(pt)
	t.Status = TaskStatus(st)
	t.NeedsAudit = needsAuditInt != 0
	t.BuilderAgent = AgentVendor(ba)
	t.AuditorAgent = AgentVendor(aa)
	t.IssueClaimed = issueClaimedInt != 0
	return &t, nil
}

// UpdateTask persists changes to an existing task and updates UpdatedAt.
func (s *Store) UpdateTask(t *Task) error {
	t.UpdatedAt = time.Now().UTC()
	needsAuditInt := 0
	if t.NeedsAudit {
		needsAuditInt = 1
	}
	issueClaimedInt := 0
	if t.IssueClaimed {
		issueClaimedInt = 1
	}
	_, err := s.db.Exec(`
		UPDATE tasks SET
			title = ?, goal = ?, repo_path = ?, task_kind = ?, project_type = ?, status = ?, sub_stage = ?, needs_audit = ?, result_markdown = ?, priority = ?,
			branch_name = ?, worktree_path = ?, base_branch = ?, head_sha = ?,
			builder_agent = ?, auditor_agent = ?, spec_json = ?, owned_files_json = ?, depends_on_json = ?, parent_id = ?, timeout_profile = ?,
			fix_loops = ?, max_fix_loops = ?, last_failure_hash = ?, last_error = ?,
			pr_url = ?, human_note = ?, issue_ref = ?, issue_claimed = ?, updated_at = ?
		WHERE id = ?`,
		t.Title, t.Goal, t.RepoPath, string(t.TaskKind), string(t.ProjectType), string(t.Status), t.SubStage, needsAuditInt, t.ResultMarkdown, t.Priority,
		t.BranchName, t.WorktreePath, t.BaseBranch, t.HeadSHA,
		string(t.BuilderAgent), string(t.AuditorAgent), t.SpecJSON, t.OwnedFilesJSON, t.DependsOnJSON, t.ParentID, t.TimeoutProfile,
		t.FixLoops, t.MaxFixLoops, t.LastFailureHash, t.LastError,
		t.PRURL, t.HumanNote, t.IssueRef, issueClaimedInt, t.UpdatedAt, t.ID,
	)
	if err != nil {
		return fmt.Errorf("update task %s: %w", t.ID, err)
	}
	return nil
}

// DeleteTask removes a task and its events, runs, and evidence from SQLite, then emits a SYSTEM event.
func (s *Store) DeleteTask(id string) error {
	if _, err := s.db.Exec(`DELETE FROM events WHERE task_id = ?`, id); err != nil {
		return fmt.Errorf("delete task events %s: %w", id, err)
	}
	res, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete task %s: %w", id, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	_ = s.AppendEvent("", "info", "SYSTEM", "Removed finished task "+id, "{}")
	return nil
}

// AreDependenciesMet checks that every parent task ID in depends_on_json is DONE or MERGED.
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
		if err != nil || !IsTerminalDone(parent.Status) {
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
		StatusPlanning:    {StatusReady, StatusRunning, StatusDone, StatusMerged, StatusBlocked, StatusCancelled},
		StatusReady:       {StatusBuilding, StatusRunning, StatusCancelled, StatusBlocked},
		StatusRunning:     {StatusAuditing, StatusVerifying, StatusHumanGate, StatusDone, StatusBlocked, StatusCancelled, StatusPlanning},
		StatusBuilding:    {StatusVerifying, StatusDone, StatusBlocked, StatusCancelled},
		StatusVerifying:   {StatusStaticAudit, StatusLiveProof, StatusAuditing, StatusBuilding, StatusRunning, StatusDone, StatusBlocked, StatusCancelled},
		StatusStaticAudit: {StatusLiveProof, StatusBuilding, StatusDone, StatusBlocked, StatusCancelled},
		StatusLiveProof:   {StatusHumanGate, StatusBuilding, StatusDone, StatusBlocked, StatusCancelled},
		StatusAuditing:    {StatusHumanGate, StatusRunning, StatusDone, StatusBlocked, StatusCancelled},
		StatusHumanGate:   {StatusDone, StatusMerged, StatusBuilding, StatusRunning, StatusPlanning, StatusCancelled, StatusBlocked},
		StatusBlocked:     {StatusReady, StatusBuilding, StatusRunning, StatusPlanning, StatusAuditing, StatusHumanGate, StatusCancelled},
	}
	for _, candidate := range allowed[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

// AddTaskMessage appends a message to a task's conversation thread and emits an SSE event.
func (s *Store) AddTaskMessage(msg TaskMessage) (*TaskMessage, error) {
	if strings.TrimSpace(msg.TaskID) == "" {
		return nil, errors.New("task_id is required")
	}
	if strings.TrimSpace(msg.Role) == "" {
		return nil, errors.New("role is required")
	}
	if strings.TrimSpace(msg.Content) == "" {
		return nil, errors.New("content is required")
	}
	if strings.TrimSpace(msg.MetadataJSON) == "" {
		msg.MetadataJSON = "{}"
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	res, err := s.db.Exec(`
		INSERT INTO task_messages (task_id, role, action_type, content, metadata_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		msg.TaskID, msg.Role, msg.ActionType, msg.Content, msg.MetadataJSON, msg.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("insert task message: %w", err)
	}
	msg.ID, _ = res.LastInsertId()
	_ = s.AppendEvent(msg.TaskID, "info", "MESSAGE", fmt.Sprintf("[%s] %s", strings.ToUpper(msg.Role), summarizeTitle(msg.Content)), "{}")
	return &msg, nil
}

// ListTaskMessages returns the full chronological message thread for a task.
func (s *Store) ListTaskMessages(taskID string) ([]TaskMessage, error) {
	rows, err := s.db.Query(`
		SELECT id, task_id, role, action_type, content, metadata_json, created_at
		FROM task_messages WHERE task_id = ? ORDER BY id ASC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskMessage
	for rows.Next() {
		var m TaskMessage
		if err := rows.Scan(&m.ID, &m.TaskID, &m.Role, &m.ActionType, &m.Content, &m.MetadataJSON, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RecordRun logs an execution attempt for a task stage.
func (s *Store) RecordRun(r TaskRun) error {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO task_runs (task_id, stage, agent, model, exit_code, duration_ms, input_tokens, output_tokens, cache_read_tokens, total_tokens, summary, raw_output_path, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.TaskID, r.Stage, r.Agent, r.Model, r.ExitCode, r.DurationMS, r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.TotalTokens, r.Summary, r.RawOutputPath, r.CreatedAt,
	)
	return err
}

// ListRuns returns recent runs for a task.
func (s *Store) ListRuns(taskID string) ([]TaskRun, error) {
	rows, err := s.db.Query(`
		SELECT id, task_id, stage, agent, model, exit_code, duration_ms, input_tokens, output_tokens, cache_read_tokens, total_tokens, summary, raw_output_path, created_at
		FROM task_runs WHERE task_id = ? ORDER BY id DESC LIMIT 50`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskRun
	for rows.Next() {
		var r TaskRun
		if err := rows.Scan(&r.ID, &r.TaskID, &r.Stage, &r.Agent, &r.Model, &r.ExitCode, &r.DurationMS, &r.InputTokens, &r.OutputTokens, &r.CacheReadTokens, &r.TotalTokens, &r.Summary, &r.RawOutputPath, &r.CreatedAt); err != nil {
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
