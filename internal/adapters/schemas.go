package adapters

// TaskSpecSchema enforces the Planner output contract.
const TaskSpecSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["summary", "task_kind", "needs_audit", "guidelines", "checklist", "project_type", "acceptance_criteria", "owned_files", "verify_commands", "dev_command", "dev_ready_url", "e2e_instructions"],
  "properties": {
    "summary": { "type": "string" },
    "task_kind": { "type": "string", "enum": ["quick", "research", "docs", "system_ops", "coding"] },
    "needs_audit": { "type": "boolean" },
    "repo_path": { "type": "string" },
    "guidelines": { "type": "array", "items": { "type": "string" } },
    "checklist": { "type": "array", "items": { "type": "string" } },
    "project_type": { "type": "string", "enum": ["none", "web", "api", "cli"] },
    "acceptance_criteria": { "type": "array", "items": { "type": "string" } },
    "owned_files": { "type": "array", "items": { "type": "string" } },
    "verify_commands": { "type": "array", "items": { "type": "string" } },
    "dev_command": { "type": "string" },
    "dev_ready_url": { "type": "string" },
    "e2e_instructions": { "type": "string" },
    "subtasks": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["key", "title", "goal", "depends_on"],
        "properties": {
          "key": { "type": "string" },
          "title": { "type": "string" },
          "goal": { "type": "string" },
          "depends_on": { "type": "array", "items": { "type": "string" } },
          "task_kind": { "type": "string", "enum": ["quick", "research", "docs", "system_ops", "coding"] },
          "needs_audit": { "type": "boolean" },
          "guidelines": { "type": "array", "items": { "type": "string" } },
          "checklist": { "type": "array", "items": { "type": "string" } },
          "owned_files": { "type": "array", "items": { "type": "string" } },
          "acceptance_criteria": { "type": "array", "items": { "type": "string" } },
          "issue_ref": { "type": "string" }
        }
      }
    }
  }
}`

// RunnerReportSchema enforces the Runner output contract for non-coding tasks.
const RunnerReportSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["summary", "result_markdown"],
  "properties": {
    "summary": { "type": "string" },
    "result_markdown": { "type": "string" },
    "sources": { "type": "array", "items": { "type": "string" } },
    "artifacts": { "type": "array", "items": { "type": "string" } },
    "commands_run": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["command", "exit_code", "output_excerpt"],
        "properties": {
          "command": { "type": "string" },
          "exit_code": { "type": "integer" },
          "output_excerpt": { "type": "string" }
        }
      }
    },
    "proposed_actions": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["id", "command", "rationale", "risk"],
        "properties": {
          "id": { "type": "string" },
          "command": { "type": "string" },
          "rationale": { "type": "string" },
          "risk": { "type": "string", "enum": ["privileged", "destructive"] },
          "rollback": { "type": "string" }
        }
      }
    },
    "notes": { "type": "string" }
  }
}`

// HumanGateDirectiveSchema enforces the Planner output contract when handling Human Gate instructions.
const HumanGateDirectiveSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["mode", "reply_markdown"],
  "properties": {
    "mode": { "type": "string", "enum": ["execute_action", "replan_loop", "direct_reply"] },
    "reply_markdown": { "type": "string" },
    "actions": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["type"],
        "properties": {
          "type": { "type": "string", "enum": ["create_pr", "push_branch", "merge_local", "export_file", "run_approved_cmd", "mark_done"] },
          "target": { "type": "string" },
          "command": { "type": "string" },
          "notes": { "type": "string" }
        }
      }
    },
    "updated_guidelines": { "type": "array", "items": { "type": "string" } },
    "updated_checklist": { "type": "array", "items": { "type": "string" } },
    "subtask_plan": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["action"],
        "properties": {
          "task_id": { "type": "string" },
          "key": { "type": "string" },
          "action": { "type": "string", "enum": ["keep", "redo", "revalidate", "cancel", "add"] },
          "title": { "type": "string" },
          "goal": { "type": "string" },
          "reason": { "type": "string" },
          "depends_on": { "type": "array", "items": { "type": "string" } }
        }
      }
    }
  }
}`

// BuildReportSchema enforces the Builder output contract.
const BuildReportSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["commit_message", "changed_files", "summary", "e2e_test_path", "notes"],
  "properties": {
    "commit_message": { "type": "string" },
    "changed_files": { "type": "array", "items": { "type": "string" } },
    "summary": { "type": "string" },
    "e2e_test_path": { "type": "string" },
    "notes": { "type": "string" }
  }
}`

// AuditVerdictSchema enforces the Cross-Lab Auditor output contract.
const AuditVerdictSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["verdict", "summary", "findings", "visual_check_notes", "confidence"],
  "properties": {
    "verdict": { "type": "string", "enum": ["APPROVED", "REVISE", "ESCALATE"] },
    "summary": { "type": "string" },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["severity", "file", "description", "fix_hint"],
        "properties": {
          "severity": { "type": "string", "enum": ["critical", "high", "medium", "low"] },
          "file": { "type": "string" },
          "description": { "type": "string" },
          "fix_hint": { "type": "string" }
        }
      }
    },
    "visual_check_notes": { "type": "string" },
    "confidence": { "type": "number" }
  }
}`
