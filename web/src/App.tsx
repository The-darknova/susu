import React, { useEffect, useMemo, useRef, useState } from "react";
import type { EvidenceManifest, QuotaResponse, StagesConfigResponse, Task, TaskEvent, TaskRun, TaskStatus } from "./types";

const COLUMNS: Array<{ key: string; title: string; statuses: TaskStatus[] }> = [
  { key: "intake", title: "1. Intake", statuses: ["INTAKE"] },
  { key: "plan", title: "2. Plan & Ready", statuses: ["PLANNING", "READY"] },
  { key: "build", title: "3. Building", statuses: ["BUILDING"] },
  { key: "audit", title: "4. Verify & Audit", statuses: ["VERIFYING", "STATIC_AUDIT", "LIVE_PROOF"] },
  { key: "human", title: "5. Human Gate", statuses: ["HUMAN_GATE"] },
  { key: "done", title: "6. Done / Blocked", statuses: ["MERGED", "BLOCKED", "CANCELLED"] }
];

export function App() {
  const [tasks, setTasks] = useState<Task[]>([]);
  const [quota, setQuota] = useState<QuotaResponse | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [selectedDetail, setSelectedDetail] = useState<{
    task: Task;
    runs: TaskRun[];
    events: TaskEvent[];
    diff: string;
    manifest: EvidenceManifest | null;
  } | null>(null);
  const [showNew, setShowNew] = useState(false);
  const [showRouting, setShowRouting] = useState(false);
  const [routingConfig, setRoutingConfig] = useState<StagesConfigResponse | null>(null);
  const [rejectNote, setRejectNote] = useState("");
  const [busyAction, setBusyAction] = useState(false);
  const [liveEvents, setLiveEvents] = useState<TaskEvent[]>([]);
  const consoleEndRef = useRef<HTMLDivElement | null>(null);

  const [newTitle, setNewTitle] = useState("");
  const [newGoal, setNewGoal] = useState("");
  const [newRepo, setNewRepo] = useState("/home/danny/allprojects/");
  const [newType, setNewType] = useState("auto");
  const [newBuilder, setNewBuilder] = useState("agy");
  const [newDependsOn, setNewDependsOn] = useState("");

  const refreshAll = async () => {
    void fetch("/api/tasks").then(async (r) => {
      if (r.ok) {
        const data = await r.json();
        setTasks(data.tasks || []);
      }
    });
    void fetch("/api/config").then(async (r) => {
      if (r.ok) {
        setRoutingConfig(await r.json());
      }
    });
    void fetch("/api/quota").then(async (r) => {
      if (r.ok) {
        setQuota(await r.json());
      }
    });
  };

  const openTask = async (id: string) => {
    setSelectedId(id);
    const [detailRes, diffRes, evRes] = await Promise.all([
      fetch(`/api/tasks/${id}`),
      fetch(`/api/tasks/${id}/diff`),
      fetch(`/api/tasks/${id}/evidence`)
    ]);
    if (!detailRes.ok) return;
    const detail = await detailRes.json();
    const diffData = diffRes.ok ? await diffRes.json() : { diff: "" };
    const evData = evRes.ok ? await evRes.json() : { manifest: null };
    setSelectedDetail({
      task: detail.task,
      runs: detail.runs || [],
      events: detail.events || [],
      diff: diffData.diff || "",
      manifest: evData.manifest || null
    });
  };

  const openRouting = async () => {
    const res = await fetch("/api/config");
    if (res.ok) {
      setRoutingConfig(await res.json());
      setShowRouting(true);
    }
  };

  useEffect(() => {
    void refreshAll();
    const timer = window.setInterval(() => void refreshAll(), 5000);
    const es = new EventSource("/api/events");
    es.addEventListener("task_event", () => {
      void refreshAll();
    });
    return () => {
      window.clearInterval(timer);
      es.close();
    };
  }, []);

  useEffect(() => {
    if (!selectedId) {
      setLiveEvents([]);
      return;
    }
    setLiveEvents([]);
    const es = new EventSource(`/api/events?task_id=${encodeURIComponent(selectedId)}`);
    es.addEventListener("task_event", (msg) => {
      try {
        const ev: TaskEvent = JSON.parse((msg as MessageEvent).data);
        setLiveEvents((prev) => (prev.some((p) => p.id === ev.id) ? prev : [...prev.slice(-199), ev]));
        void openTask(selectedId);
      } catch {
        // Ignore malformed SSE frame
      }
    });
    return () => {
      es.close();
    };
  }, [selectedId]);

  useEffect(() => {
    consoleEndRef.current?.scrollIntoView({ behavior: "smooth" });
  }, [liveEvents.length]);

  const grouped = useMemo(() => {
    const map: Record<string, Task[]> = {};
    for (const col of COLUMNS) map[col.key] = [];
    for (const t of tasks) {
      const col = COLUMNS.find((c) => c.statuses.includes(t.status));
      if (col) map[col.key].push(t);
    }
    return map;
  }, [tasks]);

  const togglePause = async () => {
    const endpoint = quota?.paused ? "/api/resume" : "/api/pause";
    await fetch(endpoint, { method: "POST" });
    await refreshAll();
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusyAction(true);
    try {
      const res = await fetch("/api/tasks", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          title: newTitle,
          goal: newGoal,
          repo_path: newRepo,
          project_type: newType,
          builder_agent: newBuilder,
          depends_on: newDependsOn.split(",").map((s) => s.trim()).filter(Boolean),
          priority: 3
        })
      });
      if (res.ok) {
        setShowNew(false);
        setNewTitle("");
        setNewGoal("");
        setNewDependsOn("");
        await refreshAll();
      } else {
        const err = await res.json();
        alert(err.error || "Failed to create task");
      }
    } finally {
      setBusyAction(false);
    }
  };

  const runAction = async (path: string, body?: object) => {
    if (!selectedId) return;
    setBusyAction(true);
    try {
      const res = await fetch(`/api/tasks/${selectedId}/${path}`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: body ? JSON.stringify(body) : undefined
      });
      const data = await res.json();
      if (!res.ok) {
        alert(data.error || "Action failed");
      } else {
        setRejectNote("");
        await refreshAll();
        await openTask(selectedId);
      }
    } finally {
      setBusyAction(false);
    }
  };

  const gem5h = quota?.quota?.gemini_five_hour_pct ?? 100;
  const gemWk = quota?.quota?.gemini_weekly_pct ?? 100;

  return (
    <div className="app">
      <header className="topbar">
        <div className="brand">
          <span className={`brand-dot ${quota?.paused ? "paused" : ""}`} />
          <h1>AGENT FACTORY</h1>
          <span className="badge">{quota?.active_workers ?? 0} active</span>
        </div>

        <div className="hud">
          <div className="quota-pill" title="AGY Gemini 5-Hour Quota Remaining">
            <span>AGY 5h: {gem5h}%</span>
            <div className="bar">
              <div className={`bar-fill ${gem5h < 25 ? "low" : ""}`} style={{ width: `${gem5h}%` }} />
            </div>
          </div>
          <div className="quota-pill" title="AGY Gemini Weekly Quota Remaining">
            <span>Weekly: {gemWk}%</span>
            <div className="bar">
              <div className={`bar-fill ${gemWk < 25 ? "low" : ""}`} style={{ width: `${gemWk}%` }} />
            </div>
          </div>
          <button className="btn" onClick={() => void openRouting()}>
            Routing
          </button>
          <button className="btn" onClick={togglePause}>
            {quota?.paused ? "Resume Fleet" : "Pause Fleet"}
          </button>
          <button className="btn btn-primary" onClick={() => setShowNew(true)}>
            + New Task
          </button>
        </div>
      </header>

      <main className="board">
        {COLUMNS.map((col) => (
          <section key={col.key} className="lane">
            <div className="lane-header">
              <span>{col.title}</span>
              <span>{grouped[col.key]?.length ?? 0}</span>
            </div>
            <div className="lane-body">
              {grouped[col.key]?.map((t) => (
                <button key={t.id} className="card" onClick={() => void openTask(t.id)}>
                  <div className="card-title">{t.title}</div>
                  <div className="card-meta">
                    <span
                      className={`badge ${
                        t.status === "HUMAN_GATE"
                          ? "badge-human"
                          : t.status === "BLOCKED"
                            ? "badge-blocked"
                            : ""
                      }`}
                    >
                      {t.status}
                    </span>
                    <span className="badge">{t.builder_agent} -&gt; {t.auditor_agent}</span>
                    {t.fix_loops > 0 && <span className="badge">fix {t.fix_loops}/{t.max_fix_loops}</span>}
                    {t.depends_on_json && t.depends_on_json !== "[]" && (
                      <span className="badge">waits on {JSON.parse(t.depends_on_json).join(",")}</span>
                    )}
                  </div>
                </button>
              ))}
            </div>
          </section>
        ))}
      </main>

      {showNew && (
        <div className="modal-backdrop modal-center" onClick={() => setShowNew(false)}>
          <form className="dialog" onClick={(e) => e.stopPropagation()} onSubmit={handleCreate}>
            <h2 style={{ margin: 0, fontSize: 17 }}>Dispatch Autonomous Task</h2>
            <label className="field">
              Title (optional)
              <input value={newTitle} onChange={(e) => setNewTitle(e.target.value)} placeholder="Add persistent dark mode" />
            </label>
            <label className="field">
              Goal & Acceptance Context
              <textarea rows={4} required value={newGoal} onChange={(e) => setNewGoal(e.target.value)} placeholder="Describe the exact feature or fix..." />
            </label>
            <label className="field">
              Repository Path
              <input required value={newRepo} onChange={(e) => setNewRepo(e.target.value)} />
            </label>
            <div className="actions-row">
              <label className="field" style={{ flex: 1 }}>
                Project Type
                <select value={newType} onChange={(e) => setNewType(e.target.value)}>
                  <option value="auto">Auto-detect</option>
                  <option value="web">Web / UI</option>
                  <option value="api">API / Backend</option>
                  <option value="cli">CLI / Library</option>
                </select>
              </label>
              <label className="field" style={{ flex: 1 }}>
                Primary Builder
                <select value={newBuilder} onChange={(e) => setNewBuilder(e.target.value)}>
                  {routingConfig?.config?.vendors ? (
                    Object.entries(routingConfig.config.vendors).map(([name, spec]) => (
                      <option key={name} value={name}>
                        {name} ({spec.default_model || spec.bin})
                      </option>
                    ))
                  ) : (
                    <>
                      <option value="agy">agy (gemini-4-neon)</option>
                      <option value="grok">grok (composer-2.5)</option>
                    </>
                  )}
                </select>
              </label>
            </div>
            <label className="field">
              Depends On (optional task IDs, comma-separated)
              <input value={newDependsOn} onChange={(e) => setNewDependsOn(e.target.value)} placeholder="t-abcd1234" />
            </label>
            <div className="actions-row" style={{ justifyContent: "flex-end" }}>
              <button type="button" className="btn" onClick={() => setShowNew(false)}>Cancel</button>
              <button type="submit" className="btn btn-primary" disabled={busyAction}>Create Card</button>
            </div>
          </form>
        </div>
      )}

      {selectedDetail && (
        <div className="modal-backdrop" onClick={() => { setSelectedId(null); setSelectedDetail(null); }}>
          <aside className="drawer" onClick={(e) => e.stopPropagation()}>
            <div className="actions-row" style={{ justifyContent: "space-between" }}>
              <div>
                <h2 style={{ margin: 0, fontSize: 18 }}>{selectedDetail.task.title}</h2>
                <div style={{ fontSize: 12, color: "var(--muted)" }}>
                  {selectedDetail.task.id} | {selectedDetail.task.status} | {selectedDetail.task.branch_name || "no branch yet"}
                </div>
              </div>
              <button className="btn" onClick={() => { setSelectedId(null); setSelectedDetail(null); }}>Close</button>
            </div>

            {selectedDetail.task.pr_url && (
              <div className="section">
                <h3>Pull Request</h3>
                <a href={selectedDetail.task.pr_url} target="_blank" rel="noreferrer" style={{ color: "var(--accent)" }}>
                  {selectedDetail.task.pr_url}
                </a>
              </div>
            )}

            {selectedDetail.manifest && (
              <div className="section">
                <h3>Live Runtime & Visual Proof ({selectedDetail.manifest.commit_sha.slice(0, 8)})</h3>
                {selectedDetail.manifest.video && (
                  <video
                    className="media-video"
                    controls
                    preload="metadata"
                    src={`/api/media/${selectedDetail.task.id}/${selectedDetail.manifest.video.path}`}
                  />
                )}
                <div style={{ fontSize: 12, color: "var(--muted)", margin: "8px 0" }}>
                  Console errors: {selectedDetail.manifest.console_errors_count} | Network 5xx: {selectedDetail.manifest.network_errors_count}
                </div>
                <div className="shots-grid">
                  {selectedDetail.manifest.screenshots?.map((sc) => (
                    <a
                      key={sc.name}
                      href={`/api/media/${selectedDetail.task.id}/${sc.path}`}
                      target="_blank"
                      rel="noreferrer"
                      className="shot-card"
                    >
                      <img src={`/api/media/${selectedDetail.task.id}/${sc.path}`} alt={sc.note} />
                      <div>{sc.note}</div>
                    </a>
                  ))}
                </div>
              </div>
            )}

            <div className="section">
              <h3>Goal & Contract</h3>
              <p style={{ margin: "0 0 8px 0", fontSize: 13 }}>{selectedDetail.task.goal}</p>
              <pre className="codebox">{selectedDetail.task.spec_json}</pre>
            </div>

            {selectedDetail.task.last_error && (
              <div className="section">
                <h3 style={{ color: "var(--red)" }}>Last Error / Findings</h3>
                <pre className="codebox">{selectedDetail.task.last_error}</pre>
              </div>
            )}

            {selectedDetail.diff && (
              <div className="section">
                <h3>Git Diff</h3>
                <pre className="codebox">{selectedDetail.diff}</pre>
              </div>
            )}

            {selectedDetail.runs.length > 0 && (
              <div className="section">
                <h3>Stage Run History (Agent &amp; Fallback Trail)</h3>
                <table className="runs-table">
                  <thead>
                    <tr>
                      <th>Stage</th>
                      <th>Agent</th>
                      <th>Model</th>
                      <th>Exit</th>
                      <th>Duration</th>
                    </tr>
                  </thead>
                  <tbody>
                    {selectedDetail.runs.map((r) => (
                      <tr key={r.id}>
                        <td>{r.stage}</td>
                        <td>{r.agent}</td>
                        <td>{r.model}</td>
                        <td>{r.exit_code}</td>
                        <td>{(r.duration_ms / 1000).toFixed(1)}s</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}

            <div className="section">
              <div className="actions-row" style={{ justifyContent: "space-between", marginBottom: 8 }}>
                <h3 style={{ margin: 0 }}>Live Agent Console</h3>
                {["PLANNING", "READY", "BUILDING", "VERIFYING", "STATIC_AUDIT", "LIVE_PROOF"].includes(selectedDetail.task.status) && (
                  <button className="btn btn-danger" style={{ padding: "4px 10px", fontSize: 12 }} disabled={busyAction} onClick={() => void runAction("abort")}>
                    Stop / Abort Worker
                  </button>
                )}
              </div>
              {selectedDetail.task.worktree_path && (
                <div style={{ fontSize: 11, color: "var(--muted)", marginBottom: 6 }}>
                  CLI attach: <code>factory attach {selectedDetail.task.id}</code> | Live watch: <code>factory watch {selectedDetail.task.id}</code>
                </div>
              )}
              <div className="live-console">
                {(liveEvents.length > 0 ? liveEvents : [...selectedDetail.events].reverse()).map((e) => {
                  const cls =
                    e.level === "error"
                      ? "error"
                      : e.level === "warn"
                        ? "warn"
                        : e.message.startsWith("[TOOL]")
                          ? "tool"
                          : e.message.startsWith("[DONE]")
                            ? "done"
                            : "";
                  const ts = new Date(e.created_at).toLocaleTimeString([], { hour12: false });
                  return (
                    <div key={e.id} className={`log-line ${cls}`}>
                      <span className="log-ts">{ts}</span>
                      [{e.stage}] {e.message}
                    </div>
                  );
                })}
                {liveEvents.length === 0 && selectedDetail.events.length === 0 && (
                  <div className="log-line" style={{ color: "var(--muted)" }}>Waiting for agent output...</div>
                )}
                <div ref={consoleEndRef} />
              </div>
            </div>

            {selectedDetail.task.status === "HUMAN_GATE" && (
              <div className="section">
                <h3>Human Approval Gate</h3>
                <div className="actions-row" style={{ marginBottom: 10 }}>
                  <button className="btn btn-success" disabled={busyAction} onClick={() => void runAction("approve")}>
                    Approve & Push PR
                  </button>
                  <button className="btn btn-danger" disabled={busyAction} onClick={() => void runAction("abort")}>
                    Abort
                  </button>
                </div>
                <div className="actions-row">
                  <input
                    style={{ flex: 1, background: "var(--bg)", border: "1px solid var(--border)", color: "var(--text)", padding: 8, borderRadius: 7 }}
                    placeholder="Request changes note (returns card to Builder)..."
                    value={rejectNote}
                    onChange={(e) => setRejectNote(e.target.value)}
                  />
                  <button
                    className="btn btn-warn"
                    disabled={busyAction || !rejectNote.trim()}
                    onClick={() => void runAction("reject", { note: rejectNote })}
                  >
                    Request Changes
                  </button>
                </div>
              </div>
            )}

            {selectedDetail.task.status === "BLOCKED" && (
              <div className="actions-row">
                <button className="btn btn-primary" disabled={busyAction} onClick={() => void runAction("retry")}>Retry Task</button>
                <button className="btn btn-danger" disabled={busyAction} onClick={() => void runAction("abort")}>Abort</button>
              </div>
            )}
          </aside>
        </div>
      )}

      {showRouting && routingConfig && (
        <div className="modal-backdrop modal-center" onClick={() => setShowRouting(false)}>
          <div className="dialog" style={{ width: "min(740px, 100%)" }} onClick={(e) => e.stopPropagation()}>
            <div className="actions-row" style={{ justifyContent: "space-between" }}>
              <h2 style={{ margin: 0, fontSize: 17 }}>Stage AI Routing &amp; Fallbacks</h2>
              <button className="btn" onClick={() => setShowRouting(false)}>Close</button>
            </div>
            <div style={{ fontSize: 12, color: "var(--muted)" }}>
              Config file: <code>{routingConfig.path}</code> | AGY floor: {routingConfig.config.quota.min_agy_pct}% | Max fix loops: {routingConfig.config.quota.max_fix_loops}
            </div>
            <table className="runs-table">
              <thead>
                <tr>
                  <th>Stage</th>
                  <th>Primary</th>
                  <th>Fallback</th>
                  <th>Cross-Lab</th>
                  <th>Caps</th>
                </tr>
              </thead>
              <tbody>
                {["planning", "building", "static_audit", "live_proof"].map((stageKey) => {
                  const r = routingConfig.config.stages[stageKey];
                  if (!r) return null;
                  return (
                    <tr key={stageKey}>
                      <td><strong>{stageKey}</strong></td>
                      <td>{r.primary.vendor}/{r.primary.model}</td>
                      <td>{r.fallback.vendor}/{r.fallback.model}</td>
                      <td>{r.cross_lab_fallback?.vendor ? `${r.cross_lab_fallback.vendor}/${r.cross_lab_fallback.model}` : r.enforce_cross_lab ? "enforced" : "-"}</td>
                      <td>{r.primary.max_turns}t / {r.primary.timeout} / idle {r.primary.idle_timeout || "4m"}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </div>
  );
}
