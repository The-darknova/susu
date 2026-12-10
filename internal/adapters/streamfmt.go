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

	typ, _ := obj["type"].(string)
	typLower := strings.ToLower(typ)

	if typLower == "ping" || typLower == "heartbeat" || typLower == "system" {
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

	// Nested Anthropic/Claude/AGY assistant message content array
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
