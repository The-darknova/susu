import React, { useState } from "react";
import type { Task } from "../types";
import {
  formatRelativeTime,
  formatTaskKind,
  getStatusTone,
  isActiveStatus,
  isTerminalDone,
  parseDependsOn,
  repoBasename
} from "../utils";
import {
  IconAlert,
  IconCheckCircle,
  IconChevronDown,
  IconExternalLink,
  IconFlag,
  IconGitBranch
} from "./Icons";

interface TaskCardProps {
  task: Task;
  index: number;
  nowMs: number;
  tasksById: Record<string, Task>;
  childrenTasks?: Task[];
  isSelected: boolean;
  onSelect: (id: string) => void;
}

export function TaskCard({
  task,
  index,
  nowMs,
  tasksById,
  childrenTasks = [],
  isSelected,
  onSelect
}: TaskCardProps) {
  const [expanded, setExpanded] = useState(false);
  const tone = getStatusTone(task.status);
  const active = isActiveStatus(task.status);
  const isGate = task.status === "HUMAN_GATE";
  const isBlocked = task.status === "BLOCKED";
  const isDone = isTerminalDone(task.status);
  const deps = parseDependsOn(task.depends_on_json);
  const unmetDeps = deps.filter((id) => !isTerminalDone(tasksById[id]?.status));
  const relTime = formatRelativeTime(task.updated_at || task.created_at, nowMs);
  const repoName = repoBasename(task.repo_path);

  const doneChildren = childrenTasks.filter((c) => isTerminalDone(c.status)).length;
  const activeChildren = childrenTasks.filter((c) => isActiveStatus(c.status)).length;

  return (
    <article
      className={`card ${isSelected ? "is-selected" : ""}`}
      data-tone={tone}
      data-active={active ? "true" : "false"}
      data-gate={isGate ? "true" : "false"}
      style={{ ["--enter-delay" as string]: `${Math.min(index * 35, 240)}ms` }}
    >
      {active && <span className="card-progress-bar" aria-hidden="true" />}

      <button type="button" className="card-main-btn" onClick={() => onSelect(task.id)}>
        <div className="card-top">
          <span className={`status-chip tone-${tone}`}>
            {active && <span className="status-pulse" aria-hidden="true" />}
            {isGate && <IconFlag size={11} />}
            {isBlocked && <IconAlert size={11} />}
            {isDone && <IconCheckCircle size={11} />}
            <span>{task.status.replace(/_/g, " ")}</span>
          </span>
          <span className="card-id-time tabular-nums">
            <span className="card-id">{task.id}</span>
            {relTime && <span> · {relTime}</span>}
          </span>
        </div>

        <div className="card-title">{task.title}</div>

        {isBlocked && task.last_error && (
          <div className="card-error-line" title={task.last_error}>
            <IconAlert size={12} />
            <span>{task.last_error}</span>
          </div>
        )}

        <div className="card-meta">
          <span className={`meta-pill meta-kind kind-${task.task_kind || "auto"}`}>
            {formatTaskKind(task.task_kind)}
          </span>

          {task.sub_stage && (
            <span className="meta-pill meta-substage" title={`Sub-stage: ${task.sub_stage}`}>
              {task.sub_stage.replace(/_/g, " ")}
            </span>
          )}

          {repoName && (
            <span className="meta-pill meta-repo" title={task.repo_path}>
              <IconGitBranch size={11} />
              <span>{repoName}</span>
              {task.project_type && task.project_type !== "auto" && (
                <span className="meta-sub">{task.project_type}</span>
              )}
            </span>
          )}

          <span
            className="meta-pill meta-agents"
            title={
              task.needs_audit === false
                ? `Runner: ${task.builder_agent} (audit skipped)`
                : `Runner: ${task.builder_agent} -> Auditor: ${task.auditor_agent}`
            }
          >
            <span className="agent-dot agent-builder" aria-hidden="true" />
            <span>{task.builder_agent}</span>
            {task.needs_audit !== false && (
              <>
                <span className="meta-arrow" aria-hidden="true">-&gt;</span>
                <span className="agent-dot agent-auditor" aria-hidden="true" />
                <span>{task.auditor_agent}</span>
              </>
            )}
          </span>

          {task.fix_loops > 0 && (
            <span className="meta-pill meta-fix tabular-nums">
              fix {task.fix_loops}/{task.max_fix_loops}
            </span>
          )}

          {task.timeout_profile && task.timeout_profile !== "standard" && (
            <span className="meta-pill meta-deps">
              {task.timeout_profile === "extended" ? "2x timeout" : "no timeout"}
            </span>
          )}

          {task.parent_id && (
            <span className="meta-pill meta-epic" title={`Subtask of ${task.parent_id}`}>
              parent: {task.parent_id}
            </span>
          )}

          {deps.length > 0 && (
            unmetDeps.length > 0 ? (
              <span className="meta-pill meta-deps" title={`Waiting on ${unmetDeps.join(", ")}`}>
                waits: {unmetDeps.join(", ")}
              </span>
            ) : (
              <span className="meta-pill meta-deps-met" title={`All dependencies done: ${deps.join(", ")}`}>
                deps met
              </span>
            )
          )}

          {task.issue_ref && (
            <span
              className="meta-pill meta-pr"
              title={`Linked issue: ${task.issue_ref}${task.issue_claimed ? " (claimed)" : ""}`}
            >
              <span>
                {task.issue_ref.startsWith("http")
                  ? `#${task.issue_ref.split("/").pop() || "issue"}`
                  : task.issue_ref}
              </span>
            </span>
          )}

          {task.pr_url && (
            <span className="meta-pill meta-pr">
              <IconExternalLink size={11} />
              <span>PR</span>
            </span>
          )}
        </div>
      </button>

      {childrenTasks.length > 0 && (
        <div className="card-subtasks-wrap">
          <button
            type="button"
            className={`card-subtasks-toggle ${expanded ? "is-open" : ""}`}
            onClick={() => setExpanded((prev) => !prev)}
            aria-expanded={expanded}
          >
            <span className="tabular-nums">
              Subtasks {doneChildren}/{childrenTasks.length} done
              {activeChildren > 0 ? ` · ${activeChildren} active` : ""}
            </span>
            <IconChevronDown size={13} className="subtasks-chevron" />
          </button>

          {expanded && (
            <div className="card-subtasks-list">
              {childrenTasks.map((child) => {
                const cTone = getStatusTone(child.status);
                return (
                  <button
                    key={child.id}
                    type="button"
                    className="card-subtask-row"
                    onClick={() => onSelect(child.id)}
                  >
                    <span className={`subtask-dot tone-${cTone}`} aria-hidden="true" />
                    <span className="card-subtask-name">{child.title}</span>
                    <span className={`subtask-status tone-${cTone}`}>
                      {child.status.replace(/_/g, " ")}
                    </span>
                  </button>
                );
              })}
            </div>
          )}
        </div>
      )}
    </article>
  );
}
