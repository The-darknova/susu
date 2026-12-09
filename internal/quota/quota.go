package quota

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// QuotaBucket stores one parsed row from `agy usage`.
type QuotaBucket struct {
	Family       string    `json:"family"`
	Window       string    `json:"window"`
	RemainingPct int       `json:"remaining_pct"`
	ResetsAt     time.Time `json:"resets_at"`
}

// Snapshot captures the latest `agy usage` telemetry.
type Snapshot struct {
	FetchedAt        time.Time     `json:"fetched_at"`
	Buckets          []QuotaBucket `json:"buckets"`
	GeminiFiveHour   int           `json:"gemini_five_hour_pct"`
	GeminiWeekly     int           `json:"gemini_weekly_pct"`
	ClaudeGPTFiveHr  int           `json:"claude_gpt_five_hour_pct"`
	ClaudeGPTWeekly  int           `json:"claude_gpt_weekly_pct"`
	RawOutput        string        `json:"raw_output"`
	FetchError       string        `json:"fetch_error,omitempty"`
}

// Poller caches `agy usage` checks to avoid spamming the CLI.
type Poller struct {
	mu       sync.RWMutex
	cacheTTL time.Duration
	last     *Snapshot
}

// NewPoller returns a quota poller with the given cache duration.
func NewPoller(cacheTTL time.Duration) *Poller {
	if cacheTTL <= 0 {
		cacheTTL = 60 * time.Second
	}
	return &Poller{cacheTTL: cacheTTL}
}

// Snapshot returns a cached or freshly polled `agy usage` snapshot.
func (p *Poller) Snapshot(ctx context.Context) Snapshot {
	p.mu.RLock()
	if p.last != nil && time.Since(p.last.FetchedAt) < p.cacheTTL {
		snap := *p.last
		p.mu.RUnlock()
		return snap
	}
	p.mu.RUnlock()

	snap := PollAgyUsage(ctx)
	p.mu.Lock()
	p.last = &snap
	p.mu.Unlock()
	return snap
}

// PollAgyUsage invokes `agy usage` and parses its tab-separated output.
func PollAgyUsage(ctx context.Context) Snapshot {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	out, err := exec.CommandContext(cctx, "agy", "usage").CombinedOutput()
	raw := strings.TrimSpace(string(out))
	if err != nil {
		return Snapshot{
			FetchedAt:  time.Now().UTC(),
			FetchError: fmt.Sprintf("agy usage failed: %v (%s)", err, raw),
			RawOutput:  raw,
		}
	}

	snap, parseErr := ParseAgyUsageTSV(raw)
	if parseErr != nil {
		snap.FetchError = parseErr.Error()
	}
	return snap
}

// ParseAgyUsageTSV parses `agy usage` TSV output deterministically.
func ParseAgyUsageTSV(raw string) (Snapshot, error) {
	snap := Snapshot{
		FetchedAt:       time.Now().UTC(),
		GeminiFiveHour:  100,
		GeminiWeekly:    100,
		ClaudeGPTFiveHr: 100,
		ClaudeGPTWeekly: 100,
		RawOutput:       raw,
	}

	lines := strings.Split(strings.TrimSpace(raw), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		family := strings.TrimSpace(parts[0])
		window := strings.TrimSpace(parts[1])
		pctStr := strings.TrimSuffix(strings.TrimSpace(parts[2]), "%")
		pct, err := strconv.Atoi(pctStr)
		if err != nil {
			return snap, fmt.Errorf("parse quota percentage %q: %w", parts[2], err)
		}

		var reset time.Time
		if len(parts) >= 4 {
			if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(parts[3])); err == nil {
				reset = parsed
			}
		}

		snap.Buckets = append(snap.Buckets, QuotaBucket{
			Family:       family,
			Window:       window,
			RemainingPct: pct,
			ResetsAt:     reset,
		})

		famLower := strings.ToLower(family)
		winLower := strings.ToLower(window)
		if strings.Contains(famLower, "gemini") {
			if strings.Contains(winLower, "five hour") {
				snap.GeminiFiveHour = pct
			} else if strings.Contains(winLower, "weekly") {
				snap.GeminiWeekly = pct
			}
		} else if strings.Contains(famLower, "claude") || strings.Contains(famLower, "gpt") {
			if strings.Contains(winLower, "five hour") {
				snap.ClaudeGPTFiveHr = pct
			} else if strings.Contains(winLower, "weekly") {
				snap.ClaudeGPTWeekly = pct
			}
		}
	}

	if len(snap.Buckets) == 0 {
		return snap, fmt.Errorf("no quota buckets parsed from output: %q", raw)
	}
	return snap, nil
}

// CheckAgyFloor returns true if Gemini 5-hour and weekly quota are at or above minPct.
func CheckAgyFloor(snap Snapshot, minPct int) (bool, string) {
	if snap.FetchError != "" {
		// Fail-open with warning if quota telemetry itself errored, or let caller decide.
		return true, snap.FetchError
	}
	if snap.GeminiFiveHour < minPct {
		return false, fmt.Sprintf("Gemini 5h quota remaining %d%% < floor %d%%", snap.GeminiFiveHour, minPct)
	}
	if snap.GeminiWeekly < minPct {
		return false, fmt.Sprintf("Gemini weekly quota remaining %d%% < floor %d%%", snap.GeminiWeekly, minPct)
	}
	return true, ""
}
