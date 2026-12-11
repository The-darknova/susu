package main

import (
	"strings"
	"testing"
)

func TestGenerateCompletion(t *testing.T) {
	for _, sh := range []string{"bash", "zsh", "fish"} {
		out, err := generateCompletion(sh)
		if err != nil {
			t.Fatalf("generateCompletion(%s) failed: %v", sh, err)
		}
		if !strings.Contains(out, "factory") || !strings.Contains(out, "timeout-profile") || !strings.Contains(out, "issue") || !strings.Contains(out, "validate") || !strings.Contains(out, "instruct") {
			t.Fatalf("completion for %s missing expected tokens", sh)
		}
	}
	if _, err := generateCompletion("powershell"); err == nil {
		t.Fatalf("expected error for unsupported shell")
	}
}
