import React, { useEffect, useState } from "react";
import type { StagesConfigResponse, VendorSpec } from "../types";
import { IconSliders, IconSparkles, IconTerminal, IconX } from "./Icons";

function resolveBuilderModel(
  name: string,
  spec: VendorSpec,
  routingConfig: StagesConfigResponse | null
): string {
  const buildingRule = routingConfig?.config?.stages?.building;
  if (buildingRule?.primary?.vendor === name && buildingRule.primary.model) {
    return buildingRule.primary.model;
  }
  if (buildingRule?.fallback?.vendor === name && buildingRule.fallback.model) {
    return buildingRule.fallback.model;
  }
  return spec.default_model || spec.bin;
}

interface NewTaskModalProps {
  newTitle: string;
  newGoal: string;
  newRepo: string;
  newKind: string;
  newType: string;
  newBuilder: string;
  newDependsOn: string;
  newTimeoutProfile: string;
  newIssueRef: string;
  busyAction: boolean;
  routingConfig: StagesConfigResponse | null;
  onTitleChange: (val: string) => void;
  onGoalChange: (val: string) => void;
  onRepoChange: (val: string) => void;
  onKindChange: (val: string) => void;
  onTypeChange: (val: string) => void;
  onBuilderChange: (val: string) => void;
  onDependsOnChange: (val: string) => void;
  onTimeoutProfileChange: (val: string) => void;
  onIssueRefChange: (val: string) => void;
  onSubmit: (e: React.FormEvent) => void;
  onClose: () => void;
}

export function NewTaskModal({
  newTitle,
  newGoal,
  newRepo,
  newKind,
  newType,
  newBuilder,
  newDependsOn,
  newTimeoutProfile,
  newIssueRef,
  busyAction,
  routingConfig,
  onTitleChange,
  onGoalChange,
  onRepoChange,
  onKindChange,
  onTypeChange,
  onBuilderChange,
  onDependsOnChange,
  onTimeoutProfileChange,
  onIssueRefChange,
  onSubmit,
  onClose
}: NewTaskModalProps) {
  const showProjectType = newKind === "coding" || newKind === "auto";
  return (
    <div className="modal-backdrop modal-center" onClick={onClose} role="presentation">
      <form
        className="dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby="new-task-title"
        onClick={(e) => e.stopPropagation()}
        onSubmit={onSubmit}
      >
        <div className="dialog-header">
          <div className="dialog-title-wrap">
            <IconSparkles size={16} />
            <h2 id="new-task-title">Dispatch Task</h2>
          </div>
          <button type="button" className="btn btn-sm" onClick={onClose} aria-label="Close modal">
            <IconX size={14} />
          </button>
        </div>

        <label className="field">
          <span>What do you want done?</span>
          <textarea
            rows={4}
            required
            value={newGoal}
            onChange={(e) => onGoalChange(e.target.value)}
            placeholder="Describe in plain words (e.g. 'What is the weather in Paris?', 'Why is docker failing?', or 'Add persistent dark mode')..."
          />
        </label>

        <div className="actions-row">
          <label className="field" style={{ flex: 1 }}>
            <span>Task Kind</span>
            <select value={newKind} onChange={(e) => onKindChange(e.target.value)}>
              <option value="auto">Auto (Planner classifies)</option>
              <option value="coding">Coding / Repo</option>
              <option value="quick">Quick Answer</option>
              <option value="research">Research</option>
              <option value="docs">Writing / Docs</option>
              <option value="system_ops">System Ops</option>
            </select>
          </label>

          <label className="field" style={{ flex: 1 }}>
            <span>Title (optional)</span>
            <input
              value={newTitle}
              onChange={(e) => onTitleChange(e.target.value)}
              placeholder="Auto-summarized from goal"
            />
          </label>
        </div>

        <label className="field">
          <span>
            Repository Path {newKind === "coding" ? "(required for coding)" : "(optional)"}
          </span>
          <input
            required={newKind === "coding"}
            value={newRepo}
            onChange={(e) => onRepoChange(e.target.value)}
            placeholder="/home/danny/allprojects/... (leave blank for non-repo tasks)"
          />
        </label>

        <div className="actions-row">
          {showProjectType && (
            <label className="field" style={{ flex: 1 }}>
              <span>Project Type</span>
              <select value={newType} onChange={(e) => onTypeChange(e.target.value)}>
                <option value="auto">Auto-detect</option>
                <option value="web">Web / UI</option>
                <option value="api">API / Backend</option>
                <option value="cli">CLI / Library</option>
              </select>
            </label>
          )}

          <label className="field" style={{ flex: 1 }}>
            <span>Primary Agent</span>
            <select value={newBuilder} onChange={(e) => onBuilderChange(e.target.value)}>
              {routingConfig?.config?.vendors ? (
                Object.entries(routingConfig.config.vendors).map(([name, spec]) => (
                  <option key={name} value={name}>
                    {name} ({resolveBuilderModel(name, spec, routingConfig)})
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

        {(newKind === "coding" || newKind === "auto") && (
          <label className="field">
            <span>GitHub Issue (optional)</span>
            <input
              value={newIssueRef}
              onChange={(e) => onIssueRefChange(e.target.value)}
              placeholder="#42 or https://github.com/owner/repo/issues/42"
            />
          </label>
        )}

        <div className="actions-row">
          <label className="field" style={{ flex: 1 }}>
            <span>Timeout Profile</span>
            <select value={newTimeoutProfile} onChange={(e) => onTimeoutProfileChange(e.target.value)}>
              <option value="standard">Standard (stage defaults)</option>
              <option value="extended">Extended (2x timeouts)</option>
              <option value="unlimited">Unlimited (no timeouts)</option>
            </select>
          </label>

          <label className="field" style={{ flex: 1 }}>
            <span>Depends On (optional IDs)</span>
            <input
              value={newDependsOn}
              onChange={(e) => onDependsOnChange(e.target.value)}
              placeholder="t-abcd1234"
            />
          </label>
        </div>

        <div className="actions-row" style={{ justifyContent: "flex-end", marginTop: 4 }}>
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={busyAction}>
            {busyAction ? "Dispatching..." : "Create Card"}
          </button>
        </div>
      </form>
    </div>
  );
}

interface RoutingModalProps {
  routingConfig: StagesConfigResponse;
  onSaveInstructions: (stage: string, instructions: string) => Promise<void>;
  onClose: () => void;
}

const STAGE_LABELS: Array<{ key: string; label: string }> = [
  { key: "planning", label: "Planning" },
  { key: "building", label: "Building" },
  { key: "static_audit", label: "Static Audit" },
  { key: "live_proof", label: "Live Proof" }
];

export function RoutingModal({ routingConfig, onSaveInstructions, onClose }: RoutingModalProps) {
  const [tab, setTab] = useState<"models" | "instructions">("models");
  const [activeStage, setActiveStage] = useState("building");
  const [draft, setDraft] = useState("");
  const [saving, setSaving] = useState(false);

  const stageCustom = routingConfig.config.stages[activeStage]?.instructions || "";
  const stageDefault = routingConfig.default_instructions?.[activeStage] || "";
  const effectiveText = stageCustom || stageDefault;

  useEffect(() => {
    setDraft(effectiveText);
  }, [activeStage, effectiveText]);

  const handleSave = async () => {
    setSaving(true);
    try {
      await onSaveInstructions(activeStage, draft);
    } finally {
      setSaving(false);
    }
  };

  const handleReset = async () => {
    setSaving(true);
    try {
      await onSaveInstructions(activeStage, "");
      setDraft(stageDefault);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="modal-backdrop modal-center" onClick={onClose} role="presentation">
      <div
        className="dialog dialog-wide"
        role="dialog"
        aria-modal="true"
        aria-labelledby="routing-modal-title"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="dialog-header">
          <div className="dialog-title-wrap">
            <IconSliders size={16} />
            <h2 id="routing-modal-title">Stage AI Routing &amp; Instructions</h2>
          </div>
          <button type="button" className="btn btn-sm" onClick={onClose}>
            <IconX size={14} />
            <span>Close</span>
          </button>
        </div>

        <div className="modal-tabs" role="tablist" aria-label="Routing sections">
          <button
            type="button"
            role="tab"
            aria-selected={tab === "models"}
            className={`modal-tab ${tab === "models" ? "is-active" : ""}`}
            onClick={() => setTab("models")}
          >
            <IconSliders size={13} />
            <span>Models &amp; Caps</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={tab === "instructions"}
            className={`modal-tab ${tab === "instructions" ? "is-active" : ""}`}
            onClick={() => setTab("instructions")}
          >
            <IconTerminal size={13} />
            <span>Stage Instructions</span>
          </button>
        </div>

        <div className="routing-chips">
          <span className="meta-pill">
            Config: <code className="inline-code">{routingConfig.path}</code>
          </span>
          <span className="meta-pill tabular-nums">
            AGY floor: {routingConfig.config.quota.min_agy_pct}%
          </span>
          <span className="meta-pill tabular-nums">
            Max concurrency: {routingConfig.config.quota.max_concurrency}
          </span>
          <span className="meta-pill tabular-nums">
            Max fix loops: {routingConfig.config.quota.max_fix_loops}
          </span>
        </div>

        {tab === "models" ? (
          <div className="table-wrap">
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
                      <td>
                        <span className="vendor-pill">{r.primary.vendor}</span>{" "}
                        <code className="inline-code">{r.primary.model}</code>
                      </td>
                      <td>
                        <span className="vendor-pill">{r.fallback.vendor}</span>{" "}
                        <code className="inline-code">{r.fallback.model}</code>
                      </td>
                      <td>
                        {r.cross_lab_fallback?.vendor ? (
                          <>
                            <span className="vendor-pill is-cross">{r.cross_lab_fallback.vendor}</span>{" "}
                            <code className="inline-code">{r.cross_lab_fallback.model}</code>
                          </>
                        ) : r.enforce_cross_lab ? (
                          <span className="meta-pill">enforced</span>
                        ) : (
                          "-"
                        )}
                      </td>
                      <td className="tabular-nums">
                        {r.primary.max_turns}t / {r.primary.timeout || "90m"} / idle {r.primary.idle_timeout || "8m"}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="instructions-pane">
            <div className="stage-pills" role="tablist" aria-label="Select stage">
              {STAGE_LABELS.map((s) => {
                const isCustom = Boolean(routingConfig.config.stages[s.key]?.instructions?.trim());
                return (
                  <button
                    key={s.key}
                    type="button"
                    role="tab"
                    aria-selected={activeStage === s.key}
                    className={`stage-pill ${activeStage === s.key ? "is-active" : ""}`}
                    onClick={() => setActiveStage(s.key)}
                  >
                    <span>{s.label}</span>
                    {isCustom && <span className="custom-badge">Custom</span>}
                  </button>
                );
              })}
            </div>

            <textarea
              className="instructions-editor"
              rows={9}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              aria-label={`${activeStage} stage instructions`}
            />

            <div className="instructions-hint">
              Dynamic task context (goal, JSON spec contract, git diff, Playwright evidence, and output schema) is automatically appended by the orchestrator. Per-repo overrides in <code>.factory/stages.yaml</code> take precedence.
            </div>

            <div className="actions-row" style={{ justifyContent: "space-between" }}>
              <button
                type="button"
                className="btn"
                disabled={saving || !stageCustom}
                onClick={() => void handleReset()}
              >
                Reset to Default
              </button>
              <button
                type="button"
                className="btn btn-primary"
                disabled={saving || draft.trim() === effectiveText.trim()}
                onClick={() => void handleSave()}
              >
                {saving ? "Saving..." : "Save Instructions"}
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
