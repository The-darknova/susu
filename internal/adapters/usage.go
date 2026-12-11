package adapters

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
)

// ExtractTokenUsage extracts aggregate token usage from NDJSON stream-json lines
// emitted by agy, grok, claude, or other compatible CLI coding agents.
func ExtractTokenUsage(lines []string) TokenUsage {
	// Pass 1: look backwards for an authoritative final result/top-level usage summary.
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}

		if ev, _ := obj["event"].(string); ev == "result" {
			if resObj, ok := obj["result"].(map[string]any); ok {
				if uMap, ok := resObj["usage"].(map[string]any); ok {
					if u, valid := parseUsageMap(uMap); valid {
						return u
					}
				}
			}
		}

		if uMap, ok := obj["usage"].(map[string]any); ok {
			if u, valid := parseUsageMap(uMap); valid {
				return u
			}
		}
	}

	// Pass 2: fallback for partial/aborted runs: sum per-step or per-message usage records.
	var total TokenUsage
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}

		if ev, _ := obj["event"].(string); ev == "step_update" {
			if su, ok := obj["step_update"].(map[string]any); ok {
				state, _ := su["state"].(string)
				if state == "" || state == "DONE" {
					if uMap, ok := su["usage"].(map[string]any); ok {
						if u, valid := parseUsageMap(uMap); valid {
							total.InputTokens += u.InputTokens
							total.OutputTokens += u.OutputTokens
							total.CacheReadTokens += u.CacheReadTokens
							total.TotalTokens += u.TotalTokens
						}
					}
				}
			}
			continue
		}

		if msgObj, ok := obj["message"].(map[string]any); ok {
			if uMap, ok := msgObj["usage"].(map[string]any); ok {
				if u, valid := parseUsageMap(uMap); valid {
					total.InputTokens += u.InputTokens
					total.OutputTokens += u.OutputTokens
					total.CacheReadTokens += u.CacheReadTokens
					total.TotalTokens += u.TotalTokens
				}
			}
		}
	}

	if total.TotalTokens == 0 && (total.InputTokens > 0 || total.OutputTokens > 0) {
		total.TotalTokens = total.InputTokens + total.OutputTokens
	}
	return total
}

// ExtractTokenUsageFromFile reads an NDJSON log file and extracts its token usage.
// Returns zero TokenUsage on any read/parse failure.
func ExtractTokenUsageFromFile(path string) TokenUsage {
	if strings.TrimSpace(path) == "" {
		return TokenUsage{}
	}
	f, err := os.Open(path)
	if err != nil {
		return TokenUsage{}
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if len(lines) == 0 {
		return TokenUsage{}
	}
	return ExtractTokenUsage(lines)
}

func parseUsageMap(m map[string]any) (TokenUsage, bool) {
	u := TokenUsage{
		InputTokens:     firstInt64(m, "input_tokens", "inputTokens", "prompt_tokens", "promptTokens"),
		OutputTokens:    firstInt64(m, "output_tokens", "outputTokens", "completion_tokens", "completionTokens"),
		CacheReadTokens: firstInt64(m, "cache_read_tokens", "cacheReadTokens", "cache_read_input_tokens", "cacheReadInputTokens"),
		TotalTokens:     firstInt64(m, "total_tokens", "totalTokens"),
	}
	if u.TotalTokens == 0 && (u.InputTokens > 0 || u.OutputTokens > 0) {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}
	if u.TotalTokens == 0 && u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 {
		return TokenUsage{}, false
	}
	return u, true
}

func firstInt64(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch n := v.(type) {
			case float64:
				if n > 0 {
					return int64(n)
				}
			case int64:
				if n > 0 {
					return n
				}
			case int:
				if n > 0 {
					return int64(n)
				}
			}
		}
	}
	return 0
}
