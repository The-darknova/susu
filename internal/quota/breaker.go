package quota

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

var (
	whitespaceRE = regexp.MustCompile(`\s+`)
	lineNumRE    = regexp.MustCompile(`:\d+(:\d+)?`)
)

// FailureSignature computes a canonical SHA-256 fingerprint for a failure + diff state
// so identical repeated failures trip the cycle breaker immediately.
func FailureSignature(stage, errOutput, diffHash string) string {
	norm := strings.ToLower(strings.TrimSpace(errOutput))
	norm = lineNumRE.ReplaceAllString(norm, ":N")
	norm = whitespaceRE.ReplaceAllString(norm, " ")
	if len(norm) > 1000 {
		norm = norm[:1000]
	}
	h := sha256.Sum256([]byte(stage + "|" + diffHash + "|" + norm))
	return hex.EncodeToString(h[:])
}

// ShouldTripBreaker decides whether a task must be moved to BLOCKED instead of retrying.
func ShouldTripBreaker(fixLoops, maxFixLoops int, prevSig, newSig string) (bool, string) {
	if prevSig != "" && prevSig == newSig {
		return true, fmt.Sprintf("cycle breaker tripped: identical failure signature %s repeated", newSig[:12])
	}
	if fixLoops >= maxFixLoops {
		return true, fmt.Sprintf("fix loop cap reached (%d/%d)", fixLoops, maxFixLoops)
	}
	return false, ""
}
