import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  IconCheckCircle,
  IconCompass,
  IconCpu,
  IconFlag,
  IconInbox,
  IconShield
} from "./components/Icons";
import { BinaryWaveBackdrop } from "./components/BinaryWaveBackdrop";
import { NewTaskModal, RoutingModal } from "./components/Modals";
import { TaskCard } from "./components/TaskCard";
import { TaskDrawer } from "./components/TaskDrawer";
import { TelemetryStrip } from "./components/TelemetryStrip";
import { ToastStack } from "./components/ToastStack";
import { Topbar } from "./components/Topbar";
import type {
  EvidenceManifest,
  FilterMode,
  QuotaResponse,
  SseStatus,
  StagesConfigResponse,
  Task,
  TaskEvent,
  TaskMessage,
  TaskRun,
  ThemeMode,
  ToastItem
} from "./types";
import { COLUMNS, isActiveStatus, isTerminalDone, parseDependsOn } from "./utils";

const MOTION_STORAGE_KEY = "agent-factory-motion";
const THEME_STORAGE_KEY = "agent-factory-theme";

function renderLaneIcon(key: string) {
  switch (key) {
    case "inbox":
      return <IconInbox size={14} />;
    case "planning":
      return <IconCompass size={14} />;
    case "running":
      return <IconCpu size={14} />;
    case "auditing":
      return <IconShield size={14} />;
    case "review":
      return <IconFlag size={14} />;
    case "done":
    default:
      return <IconCheckCircle size={14} />;
  }
}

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
    children: Task[];
    messages: TaskMessage[];
  } | null>(null);
  const [showNew, setShowNew] = useState(false);
  const [showRouting, setShowRouting] = useState(false);
  const [routingConfig, setRoutingConfig] = useState<StagesConfigResponse | null>(null);
  const [rejectNote, setRejectNote] = useState("");
  const [instructText, setInstructText] = useState("");
  const [sendingMode, setSendingMode] = useState<"instruct" | "reject" | null>(null);
  const [busyAction, setBusyAction] = useState(false);
  const [liveEvents, setLiveEvents] = useState<TaskEvent[]>([]);

  const [sseStatus, setSseStatus] = useState<SseStatus>("connecting");
  const [lastEvent, setLastEvent] = useState<TaskEvent | null>(null);
  const [lastPulseAt, setLastPulseAt] = useState<number>(() => Date.now());
  const [nowMs, setNowMs] = useState<number>(() => Date.now());
  const [filterMode, setFilterMode] = useState<FilterMode>("all");
  const [searchQuery, setSearchQuery] = useState("");
  const [motionPaused, setMotionPaused] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem(MOTION_STORAGE_KEY) === "paused";
    } catch {
      return false;
    }
  });
  const [theme, setTheme] = useState<ThemeMode>(() => {
    try {
      return window.localStorage.getItem(THEME_STORAGE_KEY) === "light" ? "light" : "dark";
    } catch {
      return "dark";
    }
  });
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const toastIdRef = useRef(1);

  const [newTitle, setNewTitle] = useState("");
  const [newGoal, setNewGoal] = useState("");
  const [newRepo, setNewRepo] = useState("");
  const [newKind, setNewKind] = useState("auto");
  const [newType, setNewType] = useState("auto");
  const [newBuilder, setNewBuilder] = useState("agy");
  const [newDependsOn, setNewDependsOn] = useState("");
  const [newTimeoutProfile, setNewTimeoutProfile] = useState("standard");
  const [newIssueRef, setNewIssueRef] = useState("");

  const pushToast = useCallback((tone: ToastItem["tone"], message: string) => {
    const id = toastIdRef.current++;
    setToasts((prev) => [...prev.slice(-3), { id, tone, message }]);
    window.setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
    }, 4000);
  }, []);

  const dismissToast = useCallback((id: number) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const refreshAll = useCallback(async () => {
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
  }, []);

  const openTask = useCallback(async (id: string) => {
    setSelectedId(id);
    const detailRes = await fetch(`/api/tasks/${id}`);
    if (!detailRes.ok) return;
    const detail = await detailRes.json();
    let manifest: EvidenceManifest | null = null;
    if (detail.evidence?.manifest_json) {
      try {
        manifest = JSON.parse(detail.evidence.manifest_json) as EvidenceManifest;
      } catch {
        manifest = null;
      }
    }
    let diff = "";
    if (detail.task?.worktree_path) {
      const diffRes = await fetch(`/api/tasks/${id}/diff`);
      if (diffRes.ok) {
        const diffData = await diffRes.json();
        diff = diffData.diff || "";
      }
    }
    setSelectedDetail({
      task: detail.task,
      runs: detail.runs || [],
      events: detail.events || [],
      diff,
      manifest,
      children: detail.children || [],
      messages: detail.messages || []
    });
  }, []);

  const openRouting = async () => {
    const res = await fetch("/api/config");
    if (res.ok) {
      setRoutingConfig(await res.json());
      setShowRouting(true);
    } else {
      pushToast("error", "Failed to load routing config");
    }
  };

  const openNewTask = async () => {
    setShowNew(true);
    try {
      const res = await fetch("/api/config");
      if (res.ok) {
        const data: StagesConfigResponse = await res.json();
        setRoutingConfig(data);
        const primaryVendor = data.config?.stages?.building?.primary?.vendor;
        if (primaryVendor && !newGoal.trim()) {
          setNewBuilder(primaryVendor);
        }
      }
    } catch {
      // Keep cached routingConfig if fetch fails
    }
  };

  useEffect(() => {
    void refreshAll();
    const timer = window.setInterval(() => void refreshAll(), 5000);
    const clock = window.setInterval(() => setNowMs(Date.now()), 30000);

    setSseStatus("connecting");
    const es = new EventSource("/api/events");
    es.onopen = () => {
      setSseStatus("live");
      setLastPulseAt(Date.now());
    };
    es.onerror = () => {
      setSseStatus(es.readyState === EventSource.CLOSED ? "offline" : "connecting");
    };
    es.addEventListener("task_event", (msg) => {
      setSseStatus("live");
      setLastPulseAt(Date.now());
      try {
        const ev: TaskEvent = JSON.parse((msg as MessageEvent).data);
        setLastEvent(ev);
      } catch {
        // Ignore malformed SSE payload
      }
      void refreshAll();
    });

    return () => {
      window.clearInterval(timer);
      window.clearInterval(clock);
      es.close();
    };
  }, [refreshAll]);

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
  }, [selectedId, openTask]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (showRouting) {
        setShowRouting(false);
      } else if (showNew) {
        setShowNew(false);
      } else if (selectedDetail) {
        setSelectedId(null);
        setSelectedDetail(null);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [showRouting, showNew, selectedDetail]);

  const toggleMotion = () => {
    setMotionPaused((prev) => {
      const next = !prev;
      try {
        window.localStorage.setItem(MOTION_STORAGE_KEY, next ? "paused" : "active");
      } catch {
        // Ignore storage errors
      }
      return next;
    });
  };

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) {
      meta.setAttribute("content", theme === "light" ? "#f1f5fb" : "#070a10");
    }
    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, theme);
    } catch {
      // Ignore storage errors
    }
  }, [theme]);

  const toggleTheme = () => {
    setTheme((prev) => (prev === "dark" ? "light" : "dark"));
  };

  const activeWorkerCount = useMemo(() => {
    const activeCards = tasks.filter((t) => isActiveStatus(t.status)).length;
    return Math.max(quota?.active_workers ?? 0, activeCards);
  }, [quota?.active_workers, tasks]);

  const childrenByParentId = useMemo(() => {
    const map: Record<string, Task[]> = {};
    for (const t of tasks) {
      if (t.parent_id) {
        if (!map[t.parent_id]) map[t.parent_id] = [];
        map[t.parent_id].push(t);
      }
    }
    return map;
  }, [tasks]);

  const filteredTasks = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return tasks.filter((t) => {
      if (t.parent_id) return false;
      if (filterMode === "active" && !isActiveStatus(t.status)) return false;
      if (filterMode === "human" && t.status !== "HUMAN_GATE") return false;
      if (filterMode === "blocked" && t.status !== "BLOCKED") return false;
      if (filterMode === "merged" && !isTerminalDone(t.status)) return false;
      if (!q) return true;
      const matchesSelf =
        t.title.toLowerCase().includes(q) ||
        t.id.toLowerCase().includes(q) ||
        t.repo_path.toLowerCase().includes(q) ||
        (t.task_kind || "").toLowerCase().includes(q) ||
        (t.branch_name || "").toLowerCase().includes(q);
      if (matchesSelf) return true;
      const kids = childrenByParentId[t.id] || [];
      return kids.some(
        (c) => c.title.toLowerCase().includes(q) || c.id.toLowerCase().includes(q)
      );
    });
  }, [tasks, childrenByParentId, filterMode, searchQuery]);

  const tasksById = useMemo(() => {
    const map: Record<string, Task> = {};
    for (const t of tasks) map[t.id] = t;
    return map;
  }, [tasks]);

  const grouped = useMemo(() => {
    const areDepsMet = (t: Task): boolean => {
      const deps = parseDependsOn(t.depends_on_json);
      return deps.every((id) => isTerminalDone(tasksById[id]?.status));
    };
    const map: Record<string, Task[]> = {};
    for (const col of COLUMNS) map[col.key] = [];
    for (const t of filteredTasks) {
      const col = COLUMNS.find((c) => c.statuses.includes(t.status));
      if (col) map[col.key].push(t);
    }
    for (const key of Object.keys(map)) {
      map[key].sort((a, b) => {
        const aMet = areDepsMet(a) ? 0 : 1;
        const bMet = areDepsMet(b) ? 0 : 1;
        if (aMet !== bMet) return aMet - bMet;
        if (b.priority !== a.priority) return b.priority - a.priority;
        return a.created_at.localeCompare(b.created_at);
      });
    }
    return map;
  }, [filteredTasks, tasksById]);

  const togglePause = async () => {
    const endpoint = quota?.paused ? "/api/resume" : "/api/pause";
    const res = await fetch(endpoint, { method: "POST" });
    if (res.ok) {
      pushToast("info", quota?.paused ? "Fleet resumed" : "Fleet paused");
      await refreshAll();
    } else {
      pushToast("error", "Failed to toggle fleet state");
    }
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
          repo_path: newRepo.trim(),
          task_kind: newKind,
          project_type: newType,
          builder_agent: newBuilder,
          depends_on: newDependsOn.split(",").map((s) => s.trim()).filter(Boolean),
          timeout_profile: newTimeoutProfile,
          issue_ref: newIssueRef.trim(),
          priority: 3
        })
      });
      if (res.ok) {
        setShowNew(false);
        setNewTitle("");
        setNewGoal("");
        setNewKind("auto");
        setNewDependsOn("");
        setNewTimeoutProfile("standard");
        setNewIssueRef("");
        pushToast("success", "Task card dispatched to queue");
        await refreshAll();
      } else {
        const err = await res.json();
        pushToast("error", err.error || "Failed to create task");
      }
    } finally {
      setBusyAction(false);
    }
  };

  const runInstruct = async (instruction: string) => {
    if (!selectedId || !instruction.trim()) return;
    setBusyAction(true);
    setSendingMode("instruct");
    try {
      const res = await fetch(`/api/tasks/${selectedId}/instruct`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ instruction: instruction.trim() })
      });
      const data = await res.json();
      if (!res.ok) {
        pushToast("error", data.error || "Instruction failed");
      } else {
        setInstructText("");
        const mode = data?.directive?.mode || "done";
        pushToast("success", `Planner handled instruction (${mode})`);
        await refreshAll();
        await openTask(selectedId);
      }
    } finally {
      setSendingMode(null);
      setBusyAction(false);
    }
  };

  const runAction = async (path: string, body?: object) => {
    if (!selectedId) return;
    setBusyAction(true);
    if (path === "reject") {
      setSendingMode("reject");
    }
    try {
      const res = await fetch(`/api/tasks/${selectedId}/${path}`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: body ? JSON.stringify(body) : undefined
      });
      const data = await res.json();
      if (!res.ok) {
        pushToast("error", data.error || "Action failed");
      } else {
        setRejectNote("");
        setInstructText("");
        pushToast("success", `Action "${path}" completed`);
        await refreshAll();
        await openTask(selectedId);
      }
    } finally {
      setSendingMode(null);
      setBusyAction(false);
    }
  };

  const handleDeleteTask = async (id: string) => {
    setBusyAction(true);
    try {
      const res = await fetch(`/api/tasks/${encodeURIComponent(id)}`, { method: "DELETE" });
      const data = await res.json();
      if (!res.ok) {
        pushToast("error", data.error || "Failed to remove card");
      } else {
        setSelectedId(null);
        setSelectedDetail(null);
        pushToast("success", `Removed card ${id}`);
        await refreshAll();
      }
    } finally {
      setBusyAction(false);
    }
  };

  const handleSaveInstructions = async (stage: string, instructions: string) => {
    const res = await fetch(`/api/config/stages/${encodeURIComponent(stage)}/instructions`, {
      method: "PUT",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ instructions })
    });
    const data = await res.json();
    if (!res.ok) {
      pushToast("error", data.error || "Failed to save stage instructions");
      return;
    }
    setRoutingConfig(data);
    pushToast("success", instructions.trim() ? `Updated ${stage} instructions` : `Reset ${stage} instructions to default`);
  };

  const handleCopy = (label: string, text: string) => {
    if (!navigator.clipboard) {
      pushToast("error", "Clipboard unavailable");
      return;
    }
    void navigator.clipboard.writeText(text).then(
      () => pushToast("info", `${label} copied`),
      () => pushToast("error", `Failed to copy ${label.toLowerCase()}`)
    );
  };

  return (
    <div
      className="app"
      data-motion={motionPaused ? "paused" : "active"}
      data-theme={theme}
      data-active-workers={activeWorkerCount > 0 ? "true" : "false"}
    >
      <div className="ambient-backdrop" aria-hidden="true">
        <BinaryWaveBackdrop activeCount={activeWorkerCount} motionPaused={motionPaused} theme={theme} />
        <div className="aurora-orb aurora-cyan" />
        <div className="aurora-orb aurora-violet" />
        <div className="aurora-grid" />
      </div>

      <Topbar
        quota={quota}
        sseStatus={sseStatus}
        lastPulseAt={lastPulseAt}
        motionPaused={motionPaused}
        theme={theme}
        onToggleMotion={toggleMotion}
        onToggleTheme={toggleTheme}
        onOpenRouting={() => void openRouting()}
        onTogglePause={() => void togglePause()}
        onOpenNewTask={() => void openNewTask()}
      />

      <TelemetryStrip
        tasks={tasks}
        filterMode={filterMode}
        onFilterChange={setFilterMode}
        searchQuery={searchQuery}
        onSearchChange={setSearchQuery}
        lastEvent={lastEvent}
      />

      <main className="board">
        {COLUMNS.map((col) => {
          const colTasks = grouped[col.key] || [];
          const hasActive = colTasks.some((t) => isActiveStatus(t.status));
          return (
            <section
              key={col.key}
              className={`lane ${hasActive ? "has-active" : ""}`}
              data-tone={col.tone}
            >
              <div className="lane-header">
                <div className="lane-title-wrap">
                  <span className="lane-icon" aria-hidden="true">
                    {renderLaneIcon(col.key)}
                  </span>
                  <span className="lane-step tabular-nums">0{col.step}</span>
                  <span className="lane-title">{col.title}</span>
                </div>
                <span className="lane-count tabular-nums">{colTasks.length}</span>
              </div>

              <div className="lane-body">
                {colTasks.length > 0 ? (
                  colTasks.map((t, idx) => (
                    <TaskCard
                      key={t.id}
                      task={t}
                      index={idx}
                      nowMs={nowMs}
                      tasksById={tasksById}
                      childrenTasks={childrenByParentId[t.id] || []}
                      isSelected={selectedId === t.id}
                      onSelect={(id) => void openTask(id)}
                    />
                  ))
                ) : (
                  <div className="lane-empty">
                    <span className="lane-empty-icon" aria-hidden="true">
                      {renderLaneIcon(col.key)}
                    </span>
                    <span>
                      {filterMode !== "all" || searchQuery ? "No matching cards" : col.emptyText}
                    </span>
                  </div>
                )}
              </div>
            </section>
          );
        })}
      </main>

      {showNew && (
        <NewTaskModal
          newTitle={newTitle}
          newGoal={newGoal}
          newRepo={newRepo}
          newKind={newKind}
          newType={newType}
          newBuilder={newBuilder}
          newDependsOn={newDependsOn}
          newTimeoutProfile={newTimeoutProfile}
          newIssueRef={newIssueRef}
          busyAction={busyAction}
          routingConfig={routingConfig}
          onTitleChange={setNewTitle}
          onGoalChange={setNewGoal}
          onRepoChange={setNewRepo}
          onKindChange={setNewKind}
          onTypeChange={setNewType}
          onBuilderChange={setNewBuilder}
          onDependsOnChange={setNewDependsOn}
          onTimeoutProfileChange={setNewTimeoutProfile}
          onIssueRefChange={setNewIssueRef}
          onSubmit={handleCreate}
          onClose={() => setShowNew(false)}
        />
      )}

      {selectedDetail && (
        <TaskDrawer
          detail={selectedDetail}
          tasksById={tasksById}
          liveEvents={liveEvents}
          rejectNote={rejectNote}
          instructText={instructText}
          sendingMode={sendingMode}
          busyAction={busyAction}
          onRejectNoteChange={setRejectNote}
          onInstructTextChange={setInstructText}
          onAction={(path, body) => void runAction(path, body)}
          onInstruct={(instruction) => void runInstruct(instruction)}
          onDelete={(id) => void handleDeleteTask(id)}
          onSelectTask={(id) => void openTask(id)}
          onCopy={handleCopy}
          onClose={() => {
            setSelectedId(null);
            setSelectedDetail(null);
          }}
        />
      )}

      {showRouting && routingConfig && (
        <RoutingModal
          routingConfig={routingConfig}
          onSaveInstructions={handleSaveInstructions}
          onClose={() => setShowRouting(false)}
        />
      )}

      <ToastStack toasts={toasts} onDismiss={dismissToast} />
    </div>
  );
}
