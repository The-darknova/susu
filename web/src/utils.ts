import type { QuotaBucket, StageTone, TaskKind, TaskStatus } from "./types";

export interface ColumnDef {
  key: string;
  step: number;
  title: string;
  shortTitle: string;
  emptyText: string;
  tone: StageTone;
  statuses: TaskStatus[];
}

export const COLUMNS: ColumnDef[] = [
  {
    key: "inbox",
    step: 1,
    title: "Inbox",
    shortTitle: "Inbox",
    emptyText: "No queued inbox tasks",
    tone: "blue",
    statuses: ["INTAKE"]
  },
  {
    key: "planning",
    step: 2,
    title: "Planning",
    shortTitle: "Plan",
    emptyText: "No tasks planning",
    tone: "violet",
    statuses: ["PLANNING", "READY"]
  },
  {
    key: "running",
    step: 3,
    title: "Running",
    shortTitle: "Run",
    emptyText: "No active runners",
    tone: "cyan",
    statuses: ["RUNNING", "BUILDING", "VERIFYING"]
  },
  {
    key: "auditing",
    step: 4,
    title: "Auditing",
    shortTitle: "Audit",
    emptyText: "No tasks auditing",
    tone: "amber",
    statuses: ["AUDITING", "STATIC_AUDIT", "LIVE_PROOF"]
  },
  {
    key: "review",
    step: 5,
    title: "Review",
    shortTitle: "Review",
    emptyText: "Nothing awaiting human review",
    tone: "emerald",
    statuses: ["HUMAN_GATE"]
  },
  {
    key: "done",
    step: 6,
    title: "Done",
    shortTitle: "Done",
    emptyText: "No completed cards yet",
    tone: "slate",
    statuses: ["DONE", "MERGED", "BLOCKED", "CANCELLED"]
  }
];

export const ACTIVE_STATUSES = new Set<TaskStatus>([
  "PLANNING",
  "RUNNING",
  "BUILDING",
  "VERIFYING",
  "STATIC_AUDIT",
  "LIVE_PROOF",
  "AUDITING"
]);

export function isActiveStatus(status: TaskStatus): boolean {
  return ACTIVE_STATUSES.has(status);
}

export function isTerminalDone(status?: TaskStatus): boolean {
  return status === "DONE" || status === "MERGED";
}

export function formatTaskKind(kind?: TaskKind | string): string {
  switch (kind) {
    case "quick":
      return "Quick";
    case "research":
      return "Research";
    case "docs":
      return "Docs";
    case "system_ops":
      return "System";
    case "coding":
      return "Coding";
    default:
      return "Auto";
  }
}

export function getStatusTone(status: TaskStatus): StageTone {
  switch (status) {
    case "INTAKE":
      return "blue";
    case "PLANNING":
    case "READY":
      return "violet";
    case "RUNNING":
    case "BUILDING":
    case "VERIFYING":
      return "cyan";
    case "AUDITING":
    case "STATIC_AUDIT":
    case "LIVE_PROOF":
      return "amber";
    case "HUMAN_GATE":
    case "DONE":
    case "MERGED":
      return "emerald";
    case "BLOCKED":
      return "red";
    case "CANCELLED":
    default:
      return "slate";
  }
}

export function repoBasename(repoPath: string): string {
  const cleaned = repoPath.replace(/\/+$/, "");
  if (!cleaned) return repoPath;
  const parts = cleaned.split("/").filter(Boolean);
  return parts[parts.length - 1] || repoPath;
}

export function parseDependsOn(json?: string): string[] {
  if (!json) return [];
  try {
    const parsed = JSON.parse(json);
    return Array.isArray(parsed) ? parsed.filter((v): v is string => typeof v === "string" && v.length > 0) : [];
  } catch {
    return [];
  }
}

export function formatPrettyJson(raw: string): string {
  if (!raw) return "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

export function formatRelativeTime(iso: string, nowMs: number): string {
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return "";
  const diffSec = Math.max(0, Math.floor((nowMs - ts) / 1000));
  if (diffSec < 10) return "just now";
  if (diffSec < 60) return `${diffSec}s ago`;
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m ago`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h ago`;
  const diffDay = Math.floor(diffHr / 24);
  return `${diffDay}d ago`;
}

export function formatResetHint(
  buckets: QuotaBucket[] | undefined,
  familyMatch: string,
  windowMatch: string
): string {
  if (!buckets || buckets.length === 0) return "";
  const hit = buckets.find(
    (b) =>
      b.family.toLowerCase().includes(familyMatch.toLowerCase()) &&
      b.window.toLowerCase().includes(windowMatch.toLowerCase())
  );
  if (!hit || !hit.resets_at || hit.resets_at.startsWith("0001-")) {
    return "";
  }
  const dt = new Date(hit.resets_at);
  if (Number.isNaN(dt.getTime())) return "";
  return `Resets ${dt.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })}`;
}

export function formatTokens(count?: number): string {
  if (!count || count <= 0) return "-";
  if (count < 1000) return String(count);
  if (count < 1_000_000) return `${(count / 1000).toFixed(1)}k`;
  return `${(count / 1_000_000).toFixed(2)}M`;
}

export function getPipelineStepIndex(status: TaskStatus): number {
  switch (status) {
    case "INTAKE":
      return 0;
    case "PLANNING":
    case "READY":
      return 1;
    case "RUNNING":
    case "BUILDING":
    case "VERIFYING":
      return 2;
    case "AUDITING":
    case "STATIC_AUDIT":
    case "LIVE_PROOF":
      return 3;
    case "HUMAN_GATE":
      return 4;
    case "DONE":
    case "MERGED":
    case "BLOCKED":
    case "CANCELLED":
    default:
      return 5;
  }
}
