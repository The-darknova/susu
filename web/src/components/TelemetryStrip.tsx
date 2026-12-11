import React from "react";
import type { FilterMode, Task, TaskEvent } from "../types";
import { isActiveStatus, isTerminalDone } from "../utils";
import { IconActivity, IconSearch, IconX } from "./Icons";

interface TelemetryStripProps {
  tasks: Task[];
  filterMode: FilterMode;
  onFilterChange: (mode: FilterMode) => void;
  searchQuery: string;
  onSearchChange: (q: string) => void;
  lastEvent: TaskEvent | null;
}

export function TelemetryStrip({
  tasks,
  filterMode,
  onFilterChange,
  searchQuery,
  onSearchChange,
  lastEvent
}: TelemetryStripProps) {
  const topLevel = tasks.filter((t) => !t.parent_id);
  const counts = {
    all: topLevel.length,
    active: topLevel.filter((t) => isActiveStatus(t.status)).length,
    human: topLevel.filter((t) => t.status === "HUMAN_GATE").length,
    blocked: topLevel.filter((t) => t.status === "BLOCKED").length,
    merged: topLevel.filter((t) => isTerminalDone(t.status)).length
  };

  const pills: Array<{ mode: FilterMode; label: string; count: number; toneClass: string }> = [
    { mode: "all", label: "All", count: counts.all, toneClass: "tone-neutral" },
    { mode: "active", label: "Running", count: counts.active, toneClass: "tone-cyan" },
    { mode: "human", label: "Review Gate", count: counts.human, toneClass: "tone-emerald" },
    { mode: "blocked", label: "Blocked", count: counts.blocked, toneClass: "tone-red" },
    { mode: "merged", label: "Done", count: counts.merged, toneClass: "tone-teal" }
  ];

  const eventTime = lastEvent
    ? new Date(lastEvent.created_at).toLocaleTimeString([], { hour12: false })
    : "";

  return (
    <section className="telemetry-strip" aria-label="Fleet telemetry and board filters">
      <div className="kpi-pills" role="group" aria-label="Filter cards by status">
        {pills.map((p) => (
          <button
            key={p.mode}
            type="button"
            className={`kpi-pill ${p.toneClass} ${filterMode === p.mode ? "is-selected" : ""} ${
              p.count > 0 && (p.mode === "active" || p.mode === "human") ? "has-pulse" : ""
            }`}
            onClick={() => onFilterChange(p.mode)}
            aria-pressed={filterMode === p.mode}
          >
            <span className="kpi-dot" aria-hidden="true" />
            <span>{p.label}</span>
            <span className="kpi-count tabular-nums">{p.count}</span>
          </button>
        ))}
      </div>

      <div className="telemetry-ticker" aria-live="polite">
        <span className="ticker-icon" aria-hidden="true">
          <IconActivity size={13} />
        </span>
        {lastEvent ? (
          <div key={lastEvent.id} className="ticker-content">
            <span className="ticker-stage">{lastEvent.stage}</span>
            <span className="ticker-msg">{lastEvent.message}</span>
            <span className="ticker-time tabular-nums">{eventTime}</span>
          </div>
        ) : (
          <div className="ticker-content ticker-idle">
            <span>Listening to fleet telemetry...</span>
          </div>
        )}
      </div>

      <div className="search-wrap">
        <IconSearch size={14} className="search-icon" />
        <input
          type="search"
          className="search-input"
          placeholder="Filter title, ID, repo, branch..."
          value={searchQuery}
          onChange={(e) => onSearchChange(e.target.value)}
          aria-label="Filter tasks"
        />
        {searchQuery && (
          <button
            type="button"
            className="search-clear"
            onClick={() => onSearchChange("")}
            aria-label="Clear search"
          >
            <IconX size={12} />
          </button>
        )}
      </div>
    </section>
  );
}
