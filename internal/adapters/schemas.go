package adapters

// TaskSpecSchema enforces the Planner output contract.
const TaskSpecSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["summary", "project_type", "acceptance_criteria", "owned_files", "verify_commands", "dev_command", "dev_ready_url", "e2e_instructions"],
  "properties": {
    "summary": { "type": "string" },
    "project_type": { "type": "string", "enum": ["web", "api", "cli"] },
    "acceptance_criteria": { "type": "array", "items": { "type": "string" } },
    "owned_files": { "type": "array", "items": { "type": "string" } },
    "verify_commands": { "type": "array", "items": { "type": "string" } },
    "dev_command": { "type": "string" },
    "dev_ready_url": { "type": "string" },
    "e2e_instructions": { "type": "string" }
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
