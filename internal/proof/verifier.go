package proof

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// CommandOutcome stores the result of one deterministic verification command.
type CommandOutcome struct {
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	OutputTail string `json:"output_tail"`
}

// VerifyReport aggregates deterministic build/lint/test outcomes.
type VerifyReport struct {
	Passed   bool             `json:"passed"`
	Outcomes []CommandOutcome `json:"outcomes"`
	Summary  string           `json:"summary"`
}

// RunVerifyCommands executes each verification command deterministically inside worktreePath.
func RunVerifyCommands(ctx context.Context, worktreePath string, commands []string) VerifyReport {
	report := VerifyReport{Passed: true}
	if len(commands) == 0 {
		report.Summary = "No deterministic verify commands configured"
		return report
	}

	for _, rawCmd := range commands {
		cmdStr := strings.TrimSpace(rawCmd)
		if cmdStr == "" {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
		start := time.Now()
		cmd := exec.CommandContext(cctx, "bash", "-lc", cmdStr)
		cmd.Dir = worktreePath

		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		err := cmd.Run()
		cancel()

		elapsed := time.Since(start).Milliseconds()
		exitCode := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				exitCode = ee.ExitCode()
			} else {
				exitCode = 1
			}
			report.Passed = false
		}

		outStr := buf.String()
		if len(outStr) > 3000 {
			outStr = outStr[len(outStr)-3000:]
		}
		report.Outcomes = append(report.Outcomes, CommandOutcome{
			Command:    cmdStr,
			ExitCode:   exitCode,
			DurationMS: elapsed,
			OutputTail: outStr,
		})
		if !report.Passed {
			report.Summary = fmt.Sprintf("Failed at `%s` (exit %d)", cmdStr, exitCode)
			return report
		}
	}

	report.Summary = fmt.Sprintf("All %d verify command(s) passed", len(report.Outcomes))
	return report
}
