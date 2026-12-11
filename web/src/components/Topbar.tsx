import React from "react";
import type { QuotaResponse, SseStatus, ThemeMode } from "../types";
import { formatResetHint } from "../utils";
import { IconMoon, IconMotion, IconPause, IconPlay, IconPlus, IconSliders, IconSun } from "./Icons";

interface TopbarProps {
  quota: QuotaResponse | null;
  sseStatus: SseStatus;
  lastPulseAt: number;
  motionPaused: boolean;
  theme: ThemeMode;
  onToggleMotion: () => void;
  onToggleTheme: () => void;
  onOpenRouting: () => void;
  onTogglePause: () => void;
  onOpenNewTask: () => void;
}

function getHealthState(pct: number): "ok" | "warn" | "crit" {
  if (pct < 15) return "crit";
  if (pct < 35) return "warn";
  return "ok";
}

export function Topbar({
  quota,
  sseStatus,
  lastPulseAt,
  motionPaused,
  theme,
  onToggleMotion,
  onToggleTheme,
  onOpenRouting,
  onTogglePause,
  onOpenNewTask
}: TopbarProps) {
  const paused = quota?.paused ?? false;
  const activeWorkers = quota?.active_workers ?? 0;

  const gem5h = quota?.quota?.gemini_five_hour_pct ?? 100;
  const gemWk = quota?.quota?.gemini_weekly_pct ?? 100;
  const cgWk = quota?.quota?.claude_gpt_weekly_pct ?? 100;

  const buckets = quota?.quota?.buckets;
  const gem5hHint = formatResetHint(buckets, "gemini", "five") || "AGY Gemini 5-Hour Quota Remaining";
  const gemWkHint = formatResetHint(buckets, "gemini", "weekly") || "AGY Gemini Weekly Quota Remaining";
  const cgWkHint = formatResetHint(buckets, "claude", "weekly") || "Claude / GPT Weekly Quota Remaining";

  const gauges = [
    { label: "AGY 5h", pct: gem5h, title: gem5hHint },
    { label: "AGY Wk", pct: gemWk, title: gemWkHint },
    { label: "Claude/GPT", pct: cgWk, title: cgWkHint }
  ];

  const sseLabel = sseStatus === "live" ? "LIVE" : sseStatus === "connecting" ? "SYNCING" : "OFFLINE";

  return (
    <header className="topbar">
      <div className="brand">
        <span className={`brand-beacon ${paused ? "is-paused" : "is-online"}`} aria-hidden="true">
          <span className="brand-beacon-ring" />
          <span className="brand-beacon-core" />
        </span>

        <div className="brand-title-wrap">
          <h1>AGENT FACTORY</h1>
          <span className="brand-subtitle">Autonomous Orchestration</span>
        </div>

        <span
          key={lastPulseAt}
          className={`live-pill is-${sseStatus}`}
          title={`Event stream: ${sseLabel}`}
        >
          <span className="live-pill-dot" aria-hidden="true" />
          <span>{sseLabel}</span>
        </span>

        <span className={`workers-pill ${activeWorkers > 0 ? "is-busy" : ""}`}>
          <span className="eq-bars" aria-hidden="true">
            <span />
            <span />
            <span />
          </span>
          <span className="tabular-nums">{activeWorkers} active</span>
        </span>
      </div>

      <div className="hud">
        <div className="quota-group" aria-label="Model quota telemetry">
          {gauges.map((g) => {
            const clamped = Math.max(0, Math.min(100, g.pct));
            const health = getHealthState(clamped);
            return (
              <div key={g.label} className={`quota-pill health-${health}`} title={g.title}>
                <div className="quota-head">
                  <span className="quota-label">{g.label}</span>
                  <span className="quota-val tabular-nums">{clamped}%</span>
                </div>
                <div className="bar" role="progressbar" aria-valuenow={clamped} aria-valuemin={0} aria-valuemax={100} aria-label={g.label}>
                  <div className="bar-fill" style={{ width: `${clamped}%` }} />
                </div>
              </div>
            );
          })}
        </div>

        <div className="hud-actions">
          <button
            type="button"
            className="btn btn-ghost"
            onClick={onToggleTheme}
            aria-label={`Switch to ${theme === "dark" ? "light" : "dark"} theme`}
            title={`Switch to ${theme === "dark" ? "light" : "dark"} theme`}
          >
            {theme === "dark" ? <IconSun size={14} /> : <IconMoon size={14} />}
            <span>{theme === "dark" ? "Light" : "Dark"}</span>
          </button>

          <button
            type="button"
            className={`btn btn-ghost ${motionPaused ? "is-calm" : ""}`}
            onClick={onToggleMotion}
            title={motionPaused ? "Resume ambient dashboard animations" : "Pause ambient dashboard animations"}
          >
            <IconMotion size={14} />
            <span>{motionPaused ? "Resume motion" : "Pause motion"}</span>
          </button>

          <button type="button" className="btn" onClick={onOpenRouting}>
            <IconSliders size={14} />
            <span>Routing</span>
          </button>

          <button
            type="button"
            className={`btn ${paused ? "btn-resume" : "btn-pause"}`}
            onClick={onTogglePause}
          >
            {paused ? <IconPlay size={14} /> : <IconPause size={14} />}
            <span>{paused ? "Resume Fleet" : "Pause Fleet"}</span>
          </button>

          <button type="button" className="btn btn-primary" onClick={onOpenNewTask}>
            <IconPlus size={14} />
            <span>New Task</span>
          </button>
        </div>
      </div>
    </header>
  );
}
