import React, { useMemo, useRef, useEffect, useState } from "react";
import type { EvidenceManifest, Task, TaskEvent, TaskMessage, TaskRun, TaskSpec } from "../types";
import {
  formatPrettyJson,
  formatTaskKind,
  formatTokens,
  getPipelineStepIndex,
  getStatusTone,
  isActiveStatus,
  isTerminalDone,
  parseDependsOn,
  repoBasename
} from "../utils";
import {
  IconAlert,
  IconBot,
  IconCheckCircle,
  IconChevronDown,
  IconCode,
  IconCopy,
  IconCpu,
  IconExternalLink,
  IconFileText,
  IconFlag,
  IconGitBranch,
  IconLayers,
  IconMessage,
  IconSend,
  IconShield,
  IconSparkles,
  IconTerminal,
  IconTrash,
  IconUser,
  IconX
} from "./Icons";
import { MarkdownView } from "./MarkdownView";

interface TaskDrawerProps {
  detail: {
    task: Task;
    runs: TaskRun[];
    events: TaskEvent[];
    diff: string;
    manifest: EvidenceManifest | null;
    children: Task[];
    messages: TaskMessage[];
  };
  tasksById: Record<string, Task>;
  liveEvents: TaskEvent[];
  rejectNote: string;
  instructText: string;
  sendingMode: "instruct" | "reject" | null;
  busyAction: boolean;
  onRejectNoteChange: (val: string) => void;
  onInstructTextChange: (val: string) => void;
  onAction: (path: string, body?: object) => void;
  onInstruct: (instruction: string) => void;
  onDelete: (id: string) => void;
  onSelectTask: (id: string) => void;
  onCopy: (label: string, text: string) => void;
  onClose: () => void;
}

type DrawerTab = "overview" | "thread" | "evidence" | "activity";
type ConsoleKind = "error" | "warn" | "tool" | "done" | "init" | "output" | "think" | "stage";
type ConsoleFilter = "all" | "key" | "tools" | "errors";

const PIPELINE_STEPS = ["Inbox", "Planning", "Running", "Auditing", "Review", "Done"];

interface ConsoleEntry {
  id: number;
  createdAt: string;
  stage: string;
  level: string;
  kind: ConsoleKind;
  badge: string;
  text: string;
  toolName?: string;
  toolArg?: string;
}

function parseTaskSpec(raw: string): TaskSpec | null {
  if (!raw || !raw.trim()) return null;
  try {
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
      return parsed as TaskSpec;
    }
    return null;
  } catch {
    return null;
  }
}

function formatToolArgs(rawArgs: string): string {
  const trimmed = rawArgs.trim();
  if (!trimmed.startsWith("{")) return trimmed;
  try {
    const obj = JSON.parse(trimmed) as Record<string, unknown>;
    const primary =
      obj.CommandLine ??
      obj.command ??
      obj.Path ??
      obj.path ??
      obj.file_path ??
      obj.target_directory ??
      obj.pattern ??
      obj.query ??
      obj.url;
    if (typeof primary === "string" && primary.trim()) {
      return primary.trim();
    }
  } catch {
    // Keep raw preview if truncated JSON
  }
  return trimmed;
}

function appendFragment(base: string, next: string): string {
  if (!base) return next;
  if (!next) return base;
  const needsSpace = !/\s$/.test(base) && !/^[\s.,;:!?)]/.test(next);
  return needsSpace ? `${base} ${next}` : `${base}${next}`;
}

function classifyEvent(e: TaskEvent): ConsoleEntry {
  const msg = e.message || "";
  if (e.level === "error" || msg.startsWith("[ERR]")) {
    return {
      id: e.id,
      createdAt: e.created_at,
      stage: e.stage,
      level: e.level,
      kind: "error",
      badge: "ERR",
      text: msg.replace(/^\[ERR\]\s*/, "")
    };
  }
  if (e.level === "warn") {
    return {
      id: e.id,
      createdAt: e.created_at,
      stage: e.stage,
      level: e.level,
      kind: "warn",
      badge: "WARN",
      text: msg
    };
  }
  if (msg.startsWith("[TOOL]")) {
    const body = msg.replace(/^\[TOOL\]\s*/, "");
    const spaceIdx = body.indexOf(" ");
    const toolName = spaceIdx > 0 ? body.slice(0, spaceIdx) : body;
    const rawArg = spaceIdx > 0 ? body.slice(spaceIdx + 1) : "";
    return {
      id: e.id,
      createdAt: e.created_at,
      stage: e.stage,
      level: e.level,
      kind: "tool",
      badge: "TOOL",
      text: body,
      toolName,
      toolArg: formatToolArgs(rawArg)
    };
  }
  if (msg.startsWith("[DONE]")) {
    return {
      id: e.id,
      createdAt: e.created_at,
      stage: e.stage,
      level: e.level,
      kind: "done",
      badge: "DONE",
      text: msg.replace(/^\[DONE\]\s*/, "")
    };
  }
  if (msg.startsWith("[INIT]")) {
    return {
      id: e.id,
      createdAt: e.created_at,
      stage: e.stage,
      level: e.level,
      kind: "init",
      badge: "INIT",
      text: msg.replace(/^\[INIT\]\s*/, "")
    };
  }
  if (msg.startsWith("[OUT]")) {
    return {
      id: e.id,
      createdAt: e.created_at,
      stage: e.stage,
      level: e.level,
      kind: "output",
      badge: "OUT",
      text: msg.replace(/^\[OUT\]\s*/, "")
    };
  }
  if (msg.startsWith("[THINK]") || e.level === "debug") {
    return {
      id: e.id,
      createdAt: e.created_at,
      stage: e.stage,
      level: e.level,
      kind: "think",
      badge: "TRACE",
      text: msg.replace(/^\[THINK\]\s*/, "")
    };
  }
  return {
    id: e.id,
    createdAt: e.created_at,
    stage: e.stage,
    level: e.level,
    kind: "stage",
    badge: "STEP",
    text: msg
  };
}

function buildConsoleEntries(events: TaskEvent[]): ConsoleEntry[] {
  const entries: ConsoleEntry[] = [];
  for (const ev of events) {
    const entry = classifyEvent(ev);
    const prev = entries[entries.length - 1];
    if (
      entry.kind === "output" &&
      prev &&
      prev.kind === "output" &&
      prev.stage === entry.stage &&
      prev.text.length < 900
    ) {
      prev.text = appendFragment(prev.text, entry.text);
      prev.createdAt = entry.createdAt;
      continue;
    }
    entries.push(entry);
  }
  return entries;
}

function renderDiffLines(diff: string) {
  const lines = diff.split("\n");
  return lines.map((line, idx) => {
    let cls = "diff-line";
    if (line.startsWith("+++") || line.startsWith("---") || line.startsWith("diff --git") || line.startsWith("index ")) {
      cls += " diff-head";
    } else if (line.startsWith("@@")) {
      cls += " diff-hunk";
    } else if (line.startsWith("+")) {
      cls += " diff-add";
    } else if (line.startsWith("-")) {
      cls += " diff-del";
    }
    return (
      <div key={idx} className={cls}>
        {line || " "}
      </div>
    );
  });
}

function renderRoleAvatar(role: string) {
  switch (role) {
    case "human":
      return <IconUser size={13} />;
    case "planner":
      return <IconBot size={13} />;
    case "runner":
      return <IconCpu size={13} />;
    case "auditor":
      return <IconShield size={13} />;
    default:
      return <IconTerminal size={13} />;
  }
}

export function TaskDrawer({
  detail,
  tasksById,
  liveEvents,
  instructText,
  sendingMode,
  busyAction,
  onInstructTextChange,
  onAction,
  onInstruct,
  onDelete,
  onSelectTask,
  onCopy,
  onClose
}: TaskDrawerProps) {
  const consoleRef = useRef<HTMLDivElement | null>(null);
  const threadEndRef = useRef<HTMLDivElement | null>(null);
  const composerRef = useRef<HTMLTextAreaElement | null>(null);
  const tabRefs = useRef<Record<DrawerTab, HTMLButtonElement | null>>({
    overview: null,
    thread: null,
    evidence: null,
    activity: null
  });

  const [activeTab, setActiveTab] = useState<DrawerTab>("overview");
  const [composerMode, setComposerMode] = useState<"instruct" | "reject">("instruct");
  const [showRawSpec, setShowRawSpec] = useState(false);
  const [consoleFilter, setConsoleFilter] = useState<ConsoleFilter>("all");
  const [showRawConsole, setShowRawConsole] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [subtasksExpanded, setSubtasksExpanded] = useState(true);
  const { task, runs, events, diff, manifest, children, messages } = detail;

  useEffect(() => {
    setConfirmDelete(false);
    setActiveTab("overview");
    setComposerMode("instruct");
  }, [task.id]);

  const active = isActiveStatus(task.status);
  const tone = getStatusTone(task.status);
  const currentStep = getPipelineStepIndex(task.status);
  const isBlocked = task.status === "BLOCKED";
  const isCancelled = task.status === "CANCELLED";
  const isDone = isTerminalDone(task.status);
  const canDelete = isDone || isCancelled;
  const showComposer = task.status === "HUMAN_GATE" || task.status === "BLOCKED";
  const resultMarkdown = (manifest?.result_markdown || task.result_markdown || "").trim();
  const hasCodingMedia = Boolean(
    manifest &&
      (manifest.video ||
        (manifest.screenshots && manifest.screenshots.length > 0) ||
        (manifest.terminal_outputs && manifest.terminal_outputs.length > 0) ||
        task.task_kind === "coding")
  );
  const pendingProposedActions = (manifest?.proposed_actions || []).filter((a) => a.status !== "executed");
  const evidenceCount =
    (manifest?.screenshots?.length || 0) +
    (manifest?.video ? 1 : 0) +
    (manifest?.commands_run?.length || 0) +
    (diff ? 1 : 0);

  const displayedEvents = liveEvents.length > 0 ? liveEvents : [...events].reverse();
  const consoleEntries = useMemo(() => buildConsoleEntries(displayedEvents), [displayedEvents]);
  const filteredEntries = useMemo(() => {
    return consoleEntries.filter((entry) => {
      if (consoleFilter === "errors") {
        return entry.kind === "error" || entry.kind === "warn";
      }
      if (consoleFilter === "tools") {
        return entry.kind === "tool" || entry.kind === "error";
      }
      if (consoleFilter === "key") {
        return entry.kind !== "think";
      }
      return true;
    });
  }, [consoleEntries, consoleFilter]);

  useEffect(() => {
    if (activeTab === "activity" && consoleRef.current) {
      consoleRef.current.scrollTop = consoleRef.current.scrollHeight;
    }
  }, [activeTab, displayedEvents.length, consoleFilter, showRawConsole]);

  useEffect(() => {
    if (activeTab === "thread" && threadEndRef.current) {
      threadEndRef.current.scrollIntoView({ block: "end", behavior: "smooth" });
    }
  }, [activeTab, messages.length, sendingMode]);

  const parsedSpec = useMemo(() => parseTaskSpec(task.spec_json), [task.spec_json]);
  const prettySpec = useMemo(() => formatPrettyJson(task.spec_json), [task.spec_json]);
  const taskDeps = useMemo(() => parseDependsOn(task.depends_on_json), [task.depends_on_json]);
  const totalRunTokens = useMemo(
    () => runs.reduce((acc, r) => acc + (r.total_tokens || 0), 0),
    [runs]
  );
  const latestPlannerReply = useMemo(() => {
    for (let i = messages.length - 1; i >= 0; i--) {
      if (messages[i].role === "planner") return messages[i].content;
    }
    return "";
  }, [messages]);

  const tabs: Array<{
    id: DrawerTab;
    label: string;
    icon: React.ReactNode;
    badge?: number;
    pulse?: "emerald" | "cyan";
  }> = [
    { id: "overview", label: "Overview", icon: <IconFileText size={13} /> },
    {
      id: "thread",
      label: "Planner Chat",
      icon: <IconMessage size={13} />,
      badge: messages.length,
      pulse: task.status === "HUMAN_GATE" ? "emerald" : undefined
    },
    {
      id: "evidence",
      label: "Evidence & Diff",
      icon: <IconCode size={13} />,
      badge: evidenceCount > 0 ? evidenceCount : undefined
    },
    {
      id: "activity",
      label: "Activity & Runs",
      icon: <IconTerminal size={13} />,
      badge: runs.length > 0 ? runs.length : undefined,
      pulse: active ? "cyan" : undefined
    }
  ];

  const handleTabKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    const order: DrawerTab[] = ["overview", "thread", "evidence", "activity"];
    const curIdx = order.indexOf(activeTab);
    let nextIdx = -1;
    if (e.key === "ArrowRight") nextIdx = (curIdx + 1) % order.length;
    else if (e.key === "ArrowLeft") nextIdx = (curIdx - 1 + order.length) % order.length;
    else if (e.key === "Home") nextIdx = 0;
    else if (e.key === "End") nextIdx = order.length - 1;
    if (nextIdx >= 0) {
      e.preventDefault();
      const target = order[nextIdx];
      setActiveTab(target);
      tabRefs.current[target]?.focus();
    }
  };

  const prefillComposer = (text: string, mode: "instruct" | "reject" = "instruct") => {
    setComposerMode(mode);
    onInstructTextChange(text);
    window.requestAnimationFrame(() => {
      composerRef.current?.focus();
    });
  };

  const submitComposer = () => {
    const trimmed = instructText.trim();
    if (!trimmed || busyAction) return;
    if (composerMode === "instruct") {
      setActiveTab("thread");
      onInstruct(trimmed);
    } else {
      onAction("reject", { note: trimmed });
    }
  };

  const handleComposerKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      if (e.nativeEvent.isComposing || e.keyCode === 229) {
        return;
      }
      submitComposer();
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose} role="presentation">
      <aside
        className="drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby="drawer-title"
        onClick={(e) => e.stopPropagation()}
      >
        {/* ZONE 1: Fixed Drawer Top Chrome */}
        <div className="drawer-top">
          <div className="drawer-header">
            <div className="drawer-title-group">
              <div className="drawer-badges">
                <span className={`status-chip tone-${tone}`}>
                  {active && <span className="status-pulse" aria-hidden="true" />}
                  <span>{task.status.replace(/_/g, " ")}</span>
                </span>

                <span className={`meta-pill meta-kind kind-${task.task_kind || "auto"}`}>
                  {formatTaskKind(task.task_kind)}
                </span>

                {task.sub_stage && (
                  <span className="meta-pill meta-substage">
                    {task.sub_stage.replace(/_/g, " ")}
                  </span>
                )}

                <button
                  type="button"
                  className="copy-pill"
                  onClick={() => onCopy("Task ID", task.id)}
                  title="Copy task ID"
                >
                  <span className="tabular-nums">{task.id}</span>
                  <IconCopy size={11} />
                </button>
              </div>

              <h2 id="drawer-title" className="drawer-title">{task.title}</h2>
            </div>

            <div className="drawer-head-actions">
              {task.pr_url && (
                <a
                  href={task.pr_url}
                  target="_blank"
                  rel="noreferrer"
                  className="btn btn-primary btn-sm"
                >
                  <IconExternalLink size={13} />
                  <span>Open PR</span>
                </a>
              )}
              {canDelete && (
                confirmDelete ? (
                  <>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busyAction}
                      onClick={() => onDelete(task.id)}
                    >
                      <IconTrash size={13} />
                      <span>Confirm</span>
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={busyAction}
                      onClick={() => setConfirmDelete(false)}
                    >
                      Cancel
                    </button>
                  </>
                ) : (
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={busyAction}
                    onClick={() => setConfirmDelete(true)}
                    title="Remove finished card from board"
                  >
                    <IconTrash size={13} />
                    <span>Remove</span>
                  </button>
                )
              )}
              <button type="button" className="btn btn-sm" onClick={onClose} aria-label="Close task inspector">
                <IconX size={14} />
                <span>Close</span>
              </button>
            </div>
          </div>

          {(task.repo_path || task.branch_name || task.issue_ref || task.parent_id || taskDeps.length > 0 || (task.timeout_profile && task.timeout_profile !== "standard")) && (
            <div className="drawer-meta-strip">
              {task.repo_path && (
                <span className="copy-pill is-static" title={task.repo_path}>
                  <span>{repoBasename(task.repo_path)}</span>
                </span>
              )}
              {task.branch_name && (
                <button
                  type="button"
                  className="copy-pill"
                  onClick={() => onCopy("Branch", task.branch_name)}
                  title={`Copy branch: ${task.branch_name}`}
                >
                  <IconGitBranch size={11} />
                  <span>{task.branch_name}</span>
                  <IconCopy size={11} />
                </button>
              )}
              {task.issue_ref && (
                task.issue_ref.startsWith("http") ? (
                  <a
                    href={task.issue_ref}
                    target="_blank"
                    rel="noreferrer"
                    className="copy-pill meta-pr"
                    title={task.issue_ref}
                  >
                    <IconExternalLink size={11} />
                    <span>#{task.issue_ref.split("/").pop() || "issue"}</span>
                  </a>
                ) : (
                  <span className="copy-pill is-static meta-pr">{task.issue_ref}</span>
                )
              )}
              {task.timeout_profile && task.timeout_profile !== "standard" && (
                <span className="meta-pill meta-deps">
                  {task.timeout_profile === "extended" ? "2x timeout" : "no timeout"}
                </span>
              )}
              {task.parent_id && (
                <button
                  type="button"
                  className="copy-pill meta-epic"
                  onClick={() => onSelectTask(task.parent_id!)}
                >
                  <IconLayers size={11} />
                  <span>parent: {task.parent_id}</span>
                </button>
              )}
              {taskDeps.map((depId) => {
                const depTask = tasksById[depId];
                const met = isTerminalDone(depTask?.status);
                return (
                  <button
                    key={depId}
                    type="button"
                    className={`copy-pill ${met ? "meta-deps-met" : "meta-deps"}`}
                    onClick={() => onSelectTask(depId)}
                  >
                    <span>{met ? "dep met" : "waits"}: {depId}</span>
                  </button>
                );
              })}
            </div>
          )}

          <nav className="pipeline-stepper" aria-label="Task lifecycle progress">
            {PIPELINE_STEPS.map((label, idx) => {
              let state: "done" | "active" | "pending" | "blocked" = "pending";
              if (isBlocked || isCancelled) {
                if (idx < currentStep) state = "done";
                else if (idx === currentStep) state = "blocked";
              } else if (isDone) {
                state = "done";
              } else if (idx < currentStep) {
                state = "done";
              } else if (idx === currentStep) {
                state = "active";
              }

              return (
                <div key={label} className={`step-node is-${state}`}>
                  <span className="step-dot" aria-hidden="true">
                    {state === "done" && <IconCheckCircle size={11} />}
                    {state === "blocked" && <IconAlert size={11} />}
                  </span>
                  <span className="step-label">{label}</span>
                </div>
              );
            })}
          </nav>

          <div
            className="drawer-tablist"
            role="tablist"
            aria-label="Task details sections"
            onKeyDown={handleTabKeyDown}
          >
            {tabs.map((tab) => {
              const selected = activeTab === tab.id;
              return (
                <button
                  key={tab.id}
                  ref={(el) => {
                    tabRefs.current[tab.id] = el;
                  }}
                  type="button"
                  role="tab"
                  id={`tab-${tab.id}`}
                  aria-selected={selected}
                  tabIndex={selected ? 0 : -1}
                  className="drawer-tab"
                  onClick={() => setActiveTab(tab.id)}
                >
                  {tab.icon}
                  <span className="drawer-tab-label">{tab.label}</span>
                  {tab.pulse && <span className={`tab-pulse-dot tone-${tab.pulse}`} aria-hidden="true" />}
                  {tab.badge !== undefined && tab.badge > 0 && (
                    <span className="drawer-tab-badge tabular-nums">{tab.badge}</span>
                  )}
                </button>
              );
            })}
          </div>
        </div>

        {/* ZONE 2: Scrollable Tab Panels */}
        <div className="drawer-scroll">
          {/* OVERVIEW PANEL */}
          <div
            role="tabpanel"
            id="panel-overview"
            aria-labelledby="tab-overview"
            hidden={activeTab !== "overview"}
          >
            {activeTab === "overview" && (
              <div className="drawer-panel-stack">
                {task.status === "HUMAN_GATE" && (
                  <div className="gate-banner">
                    <div className="gate-banner-head">
                      <div className="gate-title">
                        <IconFlag size={15} />
                        <span>Ready for Human Review</span>
                      </div>
                      <span className="gate-sub">
                        Validate to close, or instruct the Planner using the command bar below
                      </span>
                    </div>
                    <div className="actions-row">
                      <button
                        type="button"
                        className="btn btn-success"
                        disabled={busyAction}
                        onClick={() => onAction("validate")}
                      >
                        <IconCheckCircle size={14} />
                        <span>Validate &amp; Done</span>
                      </button>
                      {task.task_kind === "coding" && task.worktree_path && (
                        <button
                          type="button"
                          className="btn btn-primary"
                          disabled={busyAction}
                          onClick={() => onAction("approve")}
                        >
                          <IconExternalLink size={14} />
                          <span>Approve &amp; Push PR</span>
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-danger"
                        disabled={busyAction}
                        onClick={() => onAction("abort")}
                      >
                        Abort
                      </button>
                    </div>
                  </div>
                )}

                {task.status === "BLOCKED" && (
                  <div className="blocked-banner">
                    <div className="blocked-head">
                      <IconAlert size={16} />
                      <span>Task Blocked - Manual Intervention</span>
                    </div>
                    <div className="actions-row">
                      <button
                        type="button"
                        className="btn btn-primary"
                        disabled={busyAction}
                        onClick={() => onAction("retry")}
                      >
                        Retry Task
                      </button>
                      <button
                        type="button"
                        className="btn btn-danger"
                        disabled={busyAction}
                        onClick={() => onAction("abort")}
                      >
                        Abort
                      </button>
                    </div>
                  </div>
                )}

                {task.last_error && (
                  <section className="section section-error">
                    <h3>Last Error / Findings</h3>
                    <pre className="codebox">{task.last_error}</pre>
                  </section>
                )}

                {resultMarkdown && (
                  <section className="section result-section">
                    <div className="section-head">
                      <div className="console-title-wrap">
                        <IconSparkles size={14} />
                        <h3>Task Result &amp; Findings</h3>
                      </div>
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => onCopy("Result", resultMarkdown)}
                      >
                        <IconCopy size={12} />
                        <span>Copy Markdown</span>
                      </button>
                    </div>
                    <div className="result-md-surface">
                      <MarkdownView content={resultMarkdown} />
                    </div>

                    {manifest?.sources && manifest.sources.length > 0 && (
                      <div className="contract-block">
                        <span className="contract-label">Sources</span>
                        <div className="contract-chips">
                          {manifest.sources.map((src) => (
                            <code key={src} className="contract-chip">{src}</code>
                          ))}
                        </div>
                      </div>
                    )}

                    {manifest?.checklist_results && manifest.checklist_results.length > 0 && (
                      <div className="contract-block">
                        <span className="contract-label">Audit Checklist</span>
                        <ul className="contract-list">
                          {manifest.checklist_results.map((ci, idx) => (
                            <li key={idx}>
                              <IconCheckCircle size={13} />
                              <span>{ci.item}</span>
                            </li>
                          ))}
                        </ul>
                      </div>
                    )}
                  </section>
                )}

                {manifest?.proposed_actions && manifest.proposed_actions.length > 0 && (
                  <section className="section">
                    <div className="section-head">
                      <h3>Gated System Actions (Human Approval Required)</h3>
                      <span className="meta-pill tabular-nums">
                        {manifest.proposed_actions.length} action(s)
                      </span>
                    </div>
                    <div className="proposed-actions-list">
                      {manifest.proposed_actions.map((pa) => (
                        <div
                          key={pa.id || pa.command}
                          className={`proposed-action-card status-${pa.status || "pending"}`}
                        >
                          <div className="proposed-action-head">
                            <span className={`proof-pill ${pa.risk === "destructive" ? "is-fail" : "is-check"}`}>
                              {pa.risk}
                            </span>
                            <span className="meta-pill">{pa.status || "pending"}</span>
                            {pa.status !== "executed" && showComposer && (
                              <button
                                type="button"
                                className="btn btn-sm btn-primary"
                                disabled={busyAction}
                                onClick={() => {
                                  setActiveTab("thread");
                                  onInstruct(`Approve and run proposed command: ${pa.command}`);
                                }}
                              >
                                Approve &amp; Run
                              </button>
                            )}
                          </div>
                          <code className="proposed-action-cmd">$ {pa.command}</code>
                          <p className="proposed-action-rationale">{pa.rationale}</p>
                          {pa.rollback && (
                            <div className="proposed-action-rollback">Rollback: {pa.rollback}</div>
                          )}
                        </div>
                      ))}
                    </div>
                  </section>
                )}

                {children.length > 0 && (
                  <section className="section">
                    <div className="section-head">
                      <button
                        type="button"
                        className="subtasks-head-btn"
                        onClick={() => setSubtasksExpanded((v) => !v)}
                      >
                        <IconChevronDown
                          size={14}
                          className={`subtasks-chevron ${subtasksExpanded ? "is-open" : ""}`}
                        />
                        <h3>Grouped Subtasks ({children.length})</h3>
                      </button>
                      <span className="meta-pill tabular-nums">
                        {children.filter((c) => isTerminalDone(c.status)).length}/{children.length} done
                      </span>
                    </div>

                    {subtasksExpanded && (
                      <div className="grouped-subtasks">
                        {children.map((c) => {
                          const cTone = getStatusTone(c.status);
                          return (
                            <div key={c.id} className="grouped-subtask-card">
                              <div className="grouped-subtask-top">
                                <span className={`status-chip tone-${cTone}`}>
                                  <span>{c.status.replace(/_/g, " ")}</span>
                                </span>
                                <strong className="grouped-subtask-title">{c.title}</strong>
                                <div className="grouped-subtask-actions">
                                  {showComposer && (
                                    <button
                                      type="button"
                                      className="btn btn-sm"
                                      onClick={() => prefillComposer(`Redo subtask "${c.title}" (${c.id}): `)}
                                    >
                                      Redo...
                                    </button>
                                  )}
                                  <button
                                    type="button"
                                    className="btn btn-sm"
                                    onClick={() => onSelectTask(c.id)}
                                  >
                                    Inspect
                                  </button>
                                </div>
                              </div>
                              {c.result_markdown && (
                                <div className="grouped-subtask-preview">
                                  <MarkdownView content={c.result_markdown} compact />
                                </div>
                              )}
                              {c.last_error && (
                                <div className="card-error-line">{c.last_error}</div>
                              )}
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </section>
                )}

                <section className="section">
                  <div className="section-head">
                    <h3>Goal &amp; Plan Contract</h3>
                    {prettySpec && parsedSpec && (
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => setShowRawSpec((v) => !v)}
                      >
                        {showRawSpec ? "Formatted" : "Raw JSON"}
                      </button>
                    )}
                  </div>
                  <div className="goal-md-box">
                    <MarkdownView content={task.goal} compact />
                  </div>

                  {parsedSpec && !showRawSpec ? (
                    <div className="contract-card">
                      {(parsedSpec.summary || parsedSpec.project_type) && (
                        <div className="contract-block">
                          <div className="contract-label-row">
                            <span className="contract-label">Plan Summary</span>
                            {parsedSpec.project_type && parsedSpec.project_type !== "none" && (
                              <span className="meta-pill">{parsedSpec.project_type}</span>
                            )}
                          </div>
                          {parsedSpec.summary && (
                            <MarkdownView content={parsedSpec.summary} compact />
                          )}
                        </div>
                      )}

                      {parsedSpec.guidelines && parsedSpec.guidelines.length > 0 && (
                        <div className="contract-block">
                          <span className="contract-label">Runner Guidelines</span>
                          <ul className="contract-list">
                            {parsedSpec.guidelines.map((item, idx) => (
                              <li key={idx}>
                                <IconSparkles size={12} />
                                <span>{item}</span>
                              </li>
                            ))}
                          </ul>
                        </div>
                      )}

                      {(parsedSpec.checklist && parsedSpec.checklist.length > 0) ||
                      (parsedSpec.acceptance_criteria && parsedSpec.acceptance_criteria.length > 0) ? (
                        <div className="contract-block">
                          <span className="contract-label">Verification Checklist &amp; Criteria</span>
                          <ul className="contract-list">
                            {[...(parsedSpec.checklist || []), ...(parsedSpec.acceptance_criteria || [])].map(
                              (item, idx) => (
                                <li key={idx}>
                                  <IconCheckCircle size={13} />
                                  <span>{item}</span>
                                </li>
                              )
                            )}
                          </ul>
                        </div>
                      ) : null}

                      {parsedSpec.owned_files && parsedSpec.owned_files.length > 0 && (
                        <div className="contract-block">
                          <span className="contract-label">Owned Files</span>
                          <div className="contract-chips">
                            {parsedSpec.owned_files.map((f) => (
                              <code key={f} className="contract-chip">{f}</code>
                            ))}
                          </div>
                        </div>
                      )}

                      {((parsedSpec.verify_commands && parsedSpec.verify_commands.length > 0) ||
                        parsedSpec.dev_command ||
                        parsedSpec.dev_ready_url) && (
                        <div className="contract-block">
                          <span className="contract-label">Verification &amp; Runtime</span>
                          <div className="contract-cmds">
                            {parsedSpec.verify_commands?.map((cmd, idx) => (
                              <code key={idx} className="contract-cmd">$ {cmd}</code>
                            ))}
                            {parsedSpec.dev_command && (
                              <code className="contract-cmd">dev: {parsedSpec.dev_command}</code>
                            )}
                            {parsedSpec.dev_ready_url && (
                              <span className="contract-chip">ready: {parsedSpec.dev_ready_url}</span>
                            )}
                          </div>
                        </div>
                      )}

                      {parsedSpec.e2e_instructions && (
                        <div className="contract-block">
                          <span className="contract-label">E2E Verification Plan</span>
                          <MarkdownView content={parsedSpec.e2e_instructions} compact />
                        </div>
                      )}
                    </div>
                  ) : (
                    prettySpec && <pre className="codebox">{prettySpec}</pre>
                  )}
                </section>
              </div>
            )}
          </div>

          {/* PLANNER CHAT / THREAD PANEL */}
          <div
            role="tabpanel"
            id="panel-thread"
            aria-labelledby="tab-thread"
            hidden={activeTab !== "thread"}
          >
            {activeTab === "thread" && (
              <div className="drawer-panel-stack">
                {messages.length > 0 ? (
                  <div className="thread-conversation">
                    {messages.map((m) => (
                      <div key={m.id} className={`thread-bubble role-${m.role}`}>
                        <div className="thread-bubble-head">
                          <span className={`thread-avatar role-${m.role}`} aria-hidden="true">
                            {renderRoleAvatar(m.role)}
                          </span>
                          <span className={`thread-role role-${m.role}`}>{m.role}</span>
                          {m.action_type && <span className="thread-action">{m.action_type}</span>}
                          <span className="thread-time tabular-nums">
                            {new Date(m.created_at).toLocaleTimeString([], { hour12: false })}
                          </span>
                        </div>
                        <div className="thread-bubble-body">
                          <MarkdownView content={m.content} compact />
                        </div>
                      </div>
                    ))}
                    {sendingMode === "instruct" && (
                      <div className="thread-bubble role-planner is-thinking">
                        <div className="thread-bubble-head">
                          <span className="thread-avatar role-planner" aria-hidden="true">
                            <IconBot size={13} />
                          </span>
                          <span className="thread-role role-planner">planner</span>
                          <span className="thread-action">thinking</span>
                        </div>
                        <div className="thinking-row">
                          <span className="thinking-dots" aria-hidden="true">
                            <span />
                            <span />
                            <span />
                          </span>
                          <span>Evaluating your instruction against task context...</span>
                        </div>
                      </div>
                    )}
                    <div ref={threadEndRef} />
                  </div>
                ) : (
                  <div className="panel-empty">
                    <IconMessage size={22} />
                    <strong>No conversation messages yet</strong>
                    <span>
                      Planner classification notes, Runner outputs, and your Human Gate instructions appear here.
                    </span>
                  </div>
                )}
              </div>
            )}
          </div>

          {/* EVIDENCE & DIFF PANEL */}
          <div
            role="tabpanel"
            id="panel-evidence"
            aria-labelledby="tab-evidence"
            hidden={activeTab !== "evidence"}
          >
            {activeTab === "evidence" && (
              <div className="drawer-panel-stack">
                {manifest && hasCodingMedia && (
                  <section className="section">
                    <div className="section-head">
                      <h3>Live Runtime &amp; Visual Proof</h3>
                      {manifest.commit_sha && (
                        <span className="meta-pill tabular-nums">{manifest.commit_sha.slice(0, 8)}</span>
                      )}
                    </div>

                    {manifest.video && (
                      <video
                        className="media-video"
                        controls
                        preload="metadata"
                        src={`/api/media/${task.id}/${manifest.video.path}`}
                      />
                    )}

                    {manifest.summary && (
                      <div className="proof-summary">
                        <span className="proof-summary-label">Verification Summary</span>
                        <MarkdownView content={manifest.summary} compact />
                      </div>
                    )}

                    <div className="proof-metrics">
                      <span className={`proof-pill ${manifest.console_errors_count === 0 ? "is-ok" : "is-fail"}`}>
                        Console errors: <strong className="tabular-nums">{manifest.console_errors_count}</strong>
                      </span>
                      <span className={`proof-pill ${manifest.network_errors_count === 0 ? "is-ok" : "is-fail"}`}>
                        Network 5xx: <strong className="tabular-nums">{manifest.network_errors_count}</strong>
                      </span>
                      {manifest.verify_summary && (
                        <span className="proof-pill is-ok">{manifest.verify_summary}</span>
                      )}
                      {manifest.checks?.map((c) => (
                        <span key={c} className="proof-pill is-check">
                          {c}
                        </span>
                      ))}
                    </div>

                    {manifest.terminal_outputs && manifest.terminal_outputs.length > 0 && (
                      <div className="proof-terminal">
                        <div className="proof-terminal-title">Terminal Test Outputs</div>
                        {manifest.terminal_outputs.map((out, idx) => (
                          <div key={`${out.command}-${idx}`} className="proof-terminal-card">
                            <div className="proof-terminal-head">
                              <code className="proof-terminal-cmd">$ {out.command}</code>
                              <div className="proof-terminal-badges">
                                <span className={`proof-pill ${out.exit_code === 0 ? "is-ok" : "is-fail"}`}>
                                  exit {out.exit_code}
                                </span>
                                <span className="proof-pill tabular-nums">{out.duration_ms}ms</span>
                              </div>
                            </div>
                            <pre className="proof-terminal-output">
                              {out.output_tail?.trim() ? out.output_tail : "(no output)"}
                            </pre>
                          </div>
                        ))}
                      </div>
                    )}

                    {manifest.screenshots && manifest.screenshots.length > 0 && (
                      <div className="shots-grid">
                        {manifest.screenshots.map((sc) => (
                          <a
                            key={sc.name}
                            href={`/api/media/${task.id}/${sc.path}`}
                            target="_blank"
                            rel="noreferrer"
                            className="shot-card"
                          >
                            <img src={`/api/media/${task.id}/${sc.path}`} alt={sc.note} loading="lazy" />
                            <div className="shot-caption">{sc.note}</div>
                          </a>
                        ))}
                      </div>
                    )}
                  </section>
                )}

                {manifest?.commands_run && manifest.commands_run.length > 0 && (
                  <section className="section">
                    <div className="section-head">
                      <h3>Diagnostic &amp; System Commands Run</h3>
                      <span className="meta-pill tabular-nums">{manifest.commands_run.length} cmd</span>
                    </div>
                    <div className="proof-terminal">
                      {manifest.commands_run.map((cmdOut, idx) => (
                        <div key={`${cmdOut.command}-${idx}`} className="proof-terminal-card">
                          <div className="proof-terminal-head">
                            <code className="proof-terminal-cmd">$ {cmdOut.command}</code>
                            <span className={`proof-pill ${cmdOut.exit_code === 0 ? "is-ok" : "is-fail"}`}>
                              exit {cmdOut.exit_code}
                            </span>
                          </div>
                          <pre className="proof-terminal-output">
                            {cmdOut.output_tail?.trim() ? cmdOut.output_tail : "(no output)"}
                          </pre>
                        </div>
                      ))}
                    </div>
                  </section>
                )}

                {diff && (
                  <section className="section">
                    <div className="section-head">
                      <h3>Git Diff</h3>
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => onCopy("Diff", diff)}
                      >
                        <IconCopy size={12} />
                        <span>Copy Diff</span>
                      </button>
                    </div>
                    <div className="codebox diff-box">{renderDiffLines(diff)}</div>
                  </section>
                )}

                {!hasCodingMedia && !(manifest?.commands_run?.length) && !diff && (
                  <div className="panel-empty">
                    <IconCode size={22} />
                    <strong>No runtime media or diff yet</strong>
                    <span>
                      Captured screenshots, walkthrough videos, diagnostic command outputs, and git diffs appear here once produced.
                    </span>
                  </div>
                )}
              </div>
            )}
          </div>

          {/* ACTIVITY & RUNS PANEL */}
          <div
            role="tabpanel"
            id="panel-activity"
            aria-labelledby="tab-activity"
            hidden={activeTab !== "activity"}
          >
            {activeTab === "activity" && (
              <div className="drawer-panel-stack">
                {runs.length > 0 && (
                  <section className="section">
                    <div className="section-head">
                      <h3>Stage Run History</h3>
                      {totalRunTokens > 0 && (
                        <span className="meta-pill tabular-nums">
                          Total: {formatTokens(totalRunTokens)} tokens
                        </span>
                      )}
                    </div>
                    <div className="table-wrap">
                      <table className="runs-table">
                        <thead>
                          <tr>
                            <th>Stage</th>
                            <th>Agent</th>
                            <th>Model</th>
                            <th>Exit</th>
                            <th>Tokens</th>
                            <th>Duration</th>
                          </tr>
                        </thead>
                        <tbody>
                          {runs.map((r) => {
                            const tokHint =
                              r.total_tokens && r.total_tokens > 0
                                ? `In: ${(r.input_tokens || 0).toLocaleString()} | Out: ${(r.output_tokens || 0).toLocaleString()} | Cache read: ${(r.cache_read_tokens || 0).toLocaleString()}`
                                : undefined;
                            return (
                              <tr key={r.id}>
                                <td><strong>{r.stage}</strong></td>
                                <td>{r.agent}</td>
                                <td><code className="inline-code">{r.model}</code></td>
                                <td>
                                  <span className={`exit-pill ${r.exit_code === 0 ? "is-ok" : "is-fail"} tabular-nums`}>
                                    {r.exit_code === 0 ? "OK" : `EXIT ${r.exit_code}`}
                                  </span>
                                </td>
                                <td className="tabular-nums" title={tokHint}>
                                  {formatTokens(r.total_tokens)}
                                </td>
                                <td className="tabular-nums">{(r.duration_ms / 1000).toFixed(1)}s</td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  </section>
                )}

                <section className="section">
                  <div className="section-head">
                    <div className="console-title-wrap">
                      <IconTerminal size={14} />
                      <h3>Live Agent Console</h3>
                      {active && (
                        <span className="streaming-pill">
                          <span className="status-pulse" aria-hidden="true" />
                          <span>STREAMING</span>
                        </span>
                      )}
                    </div>

                    {["PLANNING", "READY", "RUNNING", "BUILDING", "VERIFYING", "STATIC_AUDIT", "LIVE_PROOF", "AUDITING"].includes(task.status) && (
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        disabled={busyAction}
                        onClick={() => onAction("abort")}
                      >
                        Stop / Abort Worker
                      </button>
                    )}
                  </div>

                  {task.worktree_path && (
                    <div className="cli-hints">
                      <button
                        type="button"
                        className="copy-pill"
                        onClick={() => onCopy("Attach command", `factory attach ${task.id}`)}
                      >
                        <code>factory attach {task.id}</code>
                        <IconCopy size={11} />
                      </button>
                      <button
                        type="button"
                        className="copy-pill"
                        onClick={() => onCopy("Watch command", `factory watch ${task.id}`)}
                      >
                        <code>factory watch {task.id}</code>
                        <IconCopy size={11} />
                      </button>
                    </div>
                  )}

                  <div className="console-toolbar" role="toolbar" aria-label="Console filters">
                    <div className="console-filter-group">
                      {(
                        [
                          { id: "all", label: `All (${consoleEntries.length})` },
                          { id: "key", label: "Key Steps" },
                          { id: "tools", label: "Tools" },
                          { id: "errors", label: "Errors" }
                        ] as const
                      ).map((f) => (
                        <button
                          key={f.id}
                          type="button"
                          className={`console-filter-pill ${!showRawConsole && consoleFilter === f.id ? "is-active" : ""}`}
                          onClick={() => {
                            setShowRawConsole(false);
                            setConsoleFilter(f.id);
                          }}
                        >
                          {f.label}
                        </button>
                      ))}
                    </div>
                    <button
                      type="button"
                      className={`console-filter-pill ${showRawConsole ? "is-active" : ""}`}
                      onClick={() => setShowRawConsole((v) => !v)}
                    >
                      Raw
                    </button>
                  </div>

                  <div className="live-console" ref={consoleRef}>
                    {showRawConsole ? (
                      displayedEvents.map((e) => {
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
                            <span className="log-ts tabular-nums">{ts}</span>
                            <span className="log-stage">[{e.stage}]</span> {e.message}
                          </div>
                        );
                      })
                    ) : (
                      filteredEntries.map((entry) => {
                        const ts = new Date(entry.createdAt).toLocaleTimeString([], { hour12: false });
                        return (
                          <div key={entry.id} className={`console-entry is-${entry.kind}`}>
                            <div className="console-meta">
                              <span className="log-ts tabular-nums">{ts}</span>
                              <span className="log-stage">{entry.stage}</span>
                              <span className={`console-badge is-${entry.kind}`}>{entry.badge}</span>
                            </div>
                            <div className="console-body">
                              {entry.kind === "tool" ? (
                                <>
                                  <code className="console-tool-name">{entry.toolName}</code>
                                  {entry.toolArg && (
                                    <span className="console-tool-arg">{entry.toolArg}</span>
                                  )}
                                </>
                              ) : (
                                <span>{entry.text}</span>
                              )}
                            </div>
                          </div>
                        );
                      })
                    )}
                    {(showRawConsole ? displayedEvents.length === 0 : filteredEntries.length === 0) && (
                      <div className="log-line log-idle">
                        {displayedEvents.length === 0
                          ? "Waiting for agent output..."
                          : "No matching entries for current filter."}
                      </div>
                    )}
                  </div>
                </section>
              </div>
            )}
          </div>
        </div>

        {/* ZONE 3: Enhanced Pinned Bottom Send-to-Planner Command Composer */}
        {showComposer && (
          <div className="drawer-composer-dock">
            <div className="composer-top-row">
              <div className="composer-mode-switch" role="group" aria-label="Target recipient">
                <button
                  type="button"
                  className={`composer-mode-btn ${composerMode === "instruct" ? "is-active" : ""}`}
                  onClick={() => setComposerMode("instruct")}
                >
                  <IconBot size={12} />
                  <span>Planner (Smart)</span>
                </button>
                <button
                  type="button"
                  className={`composer-mode-btn ${composerMode === "reject" ? "is-active" : ""}`}
                  onClick={() => setComposerMode("reject")}
                >
                  <IconCpu size={12} />
                  <span>Direct to Runner</span>
                </button>
              </div>

              <button
                type="button"
                className="composer-thread-link"
                onClick={() => setActiveTab("thread")}
                title={latestPlannerReply ? `Latest Planner reply: ${latestPlannerReply}` : "Open Planner Chat tab"}
              >
                <IconMessage size={12} />
                <span className="tabular-nums">Thread ({messages.length})</span>
              </button>
            </div>

            {composerMode === "instruct" && (
              <div className="composer-chips">
                {task.task_kind === "coding" && task.worktree_path && (
                  <>
                    <button
                      type="button"
                      className="composer-chip"
                      onClick={() => prefillComposer("Push branch and open a GitHub PR")}
                    >
                      Open PR
                    </button>
                    <button
                      type="button"
                      className="composer-chip"
                      onClick={() => prefillComposer("Push the branch without opening a PR")}
                    >
                      Push branch
                    </button>
                    <button
                      type="button"
                      className="composer-chip"
                      onClick={() => prefillComposer("Merge this branch locally into base branch")}
                    >
                      Merge locally
                    </button>
                  </>
                )}
                {pendingProposedActions.length > 0 && (
                  <button
                    type="button"
                    className="composer-chip is-accent"
                    onClick={() =>
                      prefillComposer(
                        `Approve and run the proposed command: ${pendingProposedActions[0].command}`
                      )
                    }
                  >
                    Approve proposed fix
                  </button>
                )}
                {children.length > 0 && (
                  <button
                    type="button"
                    className="composer-chip"
                    onClick={() =>
                      prefillComposer(`Redo subtask "${children[0].title}" (${children[0].id}): `)
                    }
                  >
                    Redo subtask...
                  </button>
                )}
                <button
                  type="button"
                  className="composer-chip"
                  onClick={() => prefillComposer("Export the final result to docs/summary.md")}
                >
                  Export markdown...
                </button>
                <button
                  type="button"
                  className="composer-chip"
                  onClick={() => prefillComposer("Mark this task Done")}
                >
                  Mark Done
                </button>
              </div>
            )}

            <form
              className="composer-shell"
              onSubmit={(e) => {
                e.preventDefault();
                submitComposer();
              }}
            >
              <label htmlFor="drawer-composer-input" className="sr-only">
                {composerMode === "instruct"
                  ? "Instruction for Planner"
                  : "Change feedback directly for Runner"}
              </label>
              <textarea
                id="drawer-composer-input"
                ref={composerRef}
                rows={2}
                className="composer-textarea"
                placeholder={
                  composerMode === "instruct"
                    ? "Tell Planner what to do (e.g. 'open PR', 'redo subtask 2 to use Redis', 'answer a follow-up')..."
                    : "Describe the exact fix to send directly back to the Runner/Builder..."
                }
                value={instructText}
                onChange={(e) => onInstructTextChange(e.target.value)}
                onKeyDown={handleComposerKeyDown}
              />
              <div className="composer-footer">
                <span className="composer-hint">
                  {sendingMode === "instruct"
                    ? "Planner is analyzing your instruction..."
                    : sendingMode === "reject"
                      ? "Sending changes directly to Runner..."
                      : "Enter to send · Shift+Enter for newline"}
                </span>
                <button
                  type="submit"
                  className={`btn btn-sm ${composerMode === "instruct" ? "btn-primary" : "btn-warn"} composer-send-btn`}
                  disabled={busyAction || !instructText.trim()}
                >
                  {sendingMode !== null ? (
                    <span className="thinking-dots" aria-hidden="true">
                      <span />
                      <span />
                      <span />
                    </span>
                  ) : (
                    <IconSend size={12} />
                  )}
                  <span>
                    {sendingMode === "instruct"
                      ? "Thinking..."
                      : sendingMode === "reject"
                        ? "Sending..."
                        : composerMode === "instruct"
                          ? "Send to Planner"
                          : "Send to Runner"}
                  </span>
                </button>
              </div>
            </form>
          </div>
        )}
      </aside>
    </div>
  );
}
