package adapters

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FormatStreamLine converts raw NDJSON/stream-json lines from agy, grok, claude, pi, omp,
// opencode, or codex into compact, human-readable console lines.
func FormatStreamLine(rawLine string) (level string, formatted string, keep bool) {
	trimmed := strings.TrimSpace(rawLine)
	if trimmed == "" {
		return "", "", false
	}

	if !strings.HasPrefix(trimmed, "{") {
		if len(trimmed) > 260 {
			trimmed = trimmed[:257] + "..."
		}
		return "debug", trimmed, true
	}

	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		if len(trimmed) > 260 {
			trimmed = trimmed[:257] + "..."
		}
		return "debug", trimmed, true
	}

	// Handle agy stream-json event envelopes: {"event":"init"|"step_update"|"result", ...}
	if ev, _ := obj["event"].(string); ev != "" {
		return formatAgyEvent(ev, obj)
	}

	typ, _ := obj["type"].(string)
	typLower := strings.ToLower(typ)

	if typLower == "ping" || typLower == "heartbeat" || typLower == "system" || typLower == "thinking" {
		return "", "", false
	}

	if typLower == "error" || obj["is_error"] == true {
		msg := firstNonEmptyString(obj, "error", "message", "text", "result")
		if msg == "" {
			msg = trimmed
		}
		return "error", "[ERR] " + clip(msg, 220), true
	}

	if typLower == "result" {
		return "info", "[DONE] Structured result emitted", true
	}

	// Nested grok tool_call envelopes: {"type":"tool_call","subtype":"started"|"completed","tool_call":{...}}
	if typLower == "tool_call" {
		if tc, ok := obj["tool_call"].(map[string]any); ok {
			subtype, _ := obj["subtype"].(string)
			return formatGrokToolCall(strings.ToLower(strings.TrimSpace(subtype)), tc)
		}
	}

	// Direct tool call fields (stream-json / OpenCode / Pi / Codex)
	if name := firstNonEmptyString(obj, "tool_name", "tool", "name"); name != "" && (typLower == "tool_use" || typLower == "tool_call" || typLower == "function_call" || obj["input"] != nil || obj["arguments"] != nil) {
		preview := compactValue(obj["input"])
		if preview == "" {
			preview = compactValue(obj["arguments"])
		}
		if preview != "" {
			return "info", fmt.Sprintf("[TOOL] %s %s", name, preview), true
		}
		return "info", "[TOOL] " + name, true
	}

	// Nested Anthropic/Claude/Grok assistant message content array
	if msgObj, ok := obj["message"].(map[string]any); ok {
		if contentArr, ok := msgObj["content"].([]any); ok {
			for _, item := range contentArr {
				block, ok := item.(map[string]any)
				if !ok {
					continue
				}
				bType, _ := block["type"].(string)
				if bType == "tool_use" {
					name, _ := block["name"].(string)
					preview := compactValue(block["input"])
					if preview != "" {
						return "info", fmt.Sprintf("[TOOL] %s %s", name, preview), true
					}
					return "info", "[TOOL] " + name, true
				}
				if bType == "text" {
					if txt, _ := block["text"].(string); strings.TrimSpace(txt) != "" {
						return "info", "[OUT] " + clip(txt, 220), true
					}
				}
			}
		}
	}

	// Delta / plain text message events
	if delta, ok := obj["delta"].(map[string]any); ok {
		if txt := firstNonEmptyString(delta, "text", "thinking"); txt != "" {
			return "info", "[OUT] " + clip(txt, 220), true
		}
	}
	if txt := firstNonEmptyString(obj, "text", "content", "message"); txt != "" {
		return "info", "[OUT] " + clip(txt, 220), true
	}

	return "", "", false
}

func formatGrokToolCall(subtype string, tc map[string]any) (string, string, bool) {
	for k, raw := range tc {
		body, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		toolName := k
		preview := ""
		switch k {
		case "shellToolCall":
			toolName = "shell"
			if args, ok := body["args"].(map[string]any); ok {
				preview = clip(firstNonEmptyString(args, "command"), 160)
			}
		case "readToolCall":
			toolName = "read"
			if args, ok := body["args"].(map[string]any); ok {
				preview = clip(firstNonEmptyString(args, "path"), 160)
			}
		case "editToolCall", "writeToolCall":
			toolName = "edit"
			if args, ok := body["args"].(map[string]any); ok {
				preview = clip(firstNonEmptyString(args, "path", "file_path"), 160)
			}
		case "function":
			if fnName, _ := body["name"].(string); strings.TrimSpace(fnName) != "" {
				toolName = strings.TrimSpace(fnName)
			}
			preview = compactValue(body["arguments"])
		default:
			if args, ok := body["args"]; ok {
				preview = compactValue(args)
			} else {
				preview = compactValue(body["arguments"])
			}
		}

		if subtype == "completed" {
			if res, ok := body["result"].(map[string]any); ok {
				if _, failed := res["failure"]; failed {
					return "error", fmt.Sprintf("[ERR] tool %s failed", toolName), true
				}
				if _, failed := res["error"]; failed {
					return "error", fmt.Sprintf("[ERR] tool %s failed", toolName), true
				}
			}
			return "", "", false
		}

		if subtype == "" || subtype == "started" {
			if preview != "" {
				return "info", fmt.Sprintf("[TOOL] %s %s", toolName, preview), true
			}
			return "info", "[TOOL] " + toolName, true
		}
		return "", "", false
	}
	return "", "", false
}

func formatAgyEvent(ev string, obj map[string]any) (string, string, bool) {
	switch ev {
	case "init":
		if initObj, ok := obj["init"].(map[string]any); ok {
			model, _ := initObj["model"].(string)
			cwd, _ := initObj["cwd"].(string)
			return "info", fmt.Sprintf("[INIT] %s in %s", model, cwd), true
		}
	case "step_update":
		su, ok := obj["step_update"].(map[string]any)
		if !ok {
			return "", "", false
		}
		stepType, _ := su["step_type"].(string)
		state, _ := su["state"].(string)
		switch stepType {
		case "tool":
			name, _ := su["tool_name"].(string)
			if state == "ACTIVE" {
				var preview string
				if info, ok := su["tool_info"].(map[string]any); ok {
					preview = compactValue(info["parameters"])
				}
				if preview != "" {
					return "info", fmt.Sprintf("[TOOL] %s %s", name, preview), true
				}
				return "info", "[TOOL] " + name, true
			}
			if state == "ERROR" {
				return "error", fmt.Sprintf("[ERR] tool %s failed", name), true
			}
			return "", "", false
		case "agent_response":
			if state != "DONE" {
				return "", "", false
			}
			if td, _ := su["text_delta"].(string); strings.TrimSpace(td) != "" {
				return "info", "[OUT] " + clip(td, 220), true
			}
			if usage, ok := su["usage"].(map[string]any); ok {
				if tot, ok := usage["total_tokens"].(float64); ok && tot > 0 {
					return "debug", fmt.Sprintf("[THINK] step %.0f tokens", tot), true
				}
			}
		}
		return "", "", false
	case "result":
		status := "SUCCESS"
		if resObj, ok := obj["result"].(map[string]any); ok {
			if st, _ := resObj["status"].(string); st != "" {
				status = st
			}
		}
		return "info", "[DONE] " + status, true
	}
	return "", "", false
}

func firstNonEmptyString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch s := v.(type) {
			case string:
				if strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			case map[string]any:
				if msg, ok := s["message"].(string); ok && strings.TrimSpace(msg) != "" {
					return strings.TrimSpace(msg)
				}
			}
		}
	}
	return ""
}

func compactValue(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return clip(string(b), 120)
}

func clip(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}
