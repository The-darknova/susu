package store

const schemaSQL = `
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;

CREATE TABLE IF NOT EXISTS tasks (
	id TEXT PRIMARY KEY,
	title TEXT NOT NULL,
	goal TEXT NOT NULL,
	repo_path TEXT NOT NULL,
	project_type TEXT NOT NULL DEFAULT 'auto',
	status TEXT NOT NULL DEFAULT 'INTAKE',
	priority INTEGER NOT NULL DEFAULT 3,
	branch_name TEXT NOT NULL DEFAULT '',
	worktree_path TEXT NOT NULL DEFAULT '',
	base_branch TEXT NOT NULL DEFAULT '',
	head_sha TEXT NOT NULL DEFAULT '',
	builder_agent TEXT NOT NULL DEFAULT 'agy',
	auditor_agent TEXT NOT NULL DEFAULT 'grok',
	spec_json TEXT NOT NULL DEFAULT '{}',
	owned_files_json TEXT NOT NULL DEFAULT '[]',
	depends_on_json TEXT NOT NULL DEFAULT '[]',
	fix_loops INTEGER NOT NULL DEFAULT 0,
	max_fix_loops INTEGER NOT NULL DEFAULT 2,
	last_failure_hash TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	pr_url TEXT NOT NULL DEFAULT '',
	human_note TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_tasks_status_priority ON tasks(status, priority DESC, created_at ASC);

CREATE TABLE IF NOT EXISTS task_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
	stage TEXT NOT NULL,
	agent TEXT NOT NULL,
	model TEXT NOT NULL,
	exit_code INTEGER NOT NULL,
	duration_ms INTEGER NOT NULL,
	summary TEXT NOT NULL DEFAULT '',
	raw_output_path TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_task_runs_task_id ON task_runs(task_id, created_at DESC);

CREATE TABLE IF NOT EXISTS events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id TEXT NOT NULL DEFAULT '',
	level TEXT NOT NULL DEFAULT 'info',
	stage TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL,
	payload_json TEXT NOT NULL DEFAULT '{}',
	created_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_events_task_id ON events(task_id, id DESC);

CREATE TABLE IF NOT EXISTS evidence (
	task_id TEXT PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
	commit_sha TEXT NOT NULL,
	manifest_json TEXT NOT NULL,
	verified INTEGER NOT NULL DEFAULT 0,
	verified_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS kv_state (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);
`
