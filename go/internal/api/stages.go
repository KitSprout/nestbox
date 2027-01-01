package api

import (
	"strconv"
	"strings"
)

// stage says where a switch is, in words: doing while it is there, failed after "failed".
type stage struct{ doing, failed string }

// stages are those of nestbox's switches, then those of Claude Code's.
var stages = map[string]stage{
	"fetch":    {"getting its files", "while getting its files"},
	"check":    {"checking this host", "at the check of this host"},
	"warden":   {"starting its background process", "while starting its background process"},
	"services": {"restarting the services", "while restarting the services"},
	"backup":   {"copying the stored data", "while copying the stored data"},
	"convert":  {"changing the stored data", "while changing the stored data"},
	"keeper":   {"restarting nestbox on it", "while restarting nestbox on it"},
	"start":    {"starting it", "while starting it"},
	"done":     {"ending", "at its end"},
	"canary":   {"trying it in one folder first", "while trying it in one folder"},
	"rollout":  {"restarting the others", "while restarting the other folders"},
	"rollback": {"going back", "while going back"},
}

// StageDoing is what a switch does at a stage.
func StageDoing(code string) string {
	if s, is := stages[code]; is {
		return s.doing
	}
	return strings.ReplaceAll(code, "_", " ")
}

// StageFailed is where a switch failed, or was cut off, for the words after that.
func StageFailed(code string) string {
	if s, is := stages[code]; is {
		return s.failed
	}
	if code == "" {
		return "before its first step"
	}
	return "at " + strings.ReplaceAll(code, "_", " ")
}

// Newer says whether the version a is above b, both as 1.2.3 with what else they have after a
// hyphen, which counts for nothing here. It is for the words of a text alone; which version
// is taken is decided by package releases.
func Newer(a, b string) bool {
	x, y := numbers(a), numbers(b)
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

func numbers(v string) (out [3]int) {
	v, _, _ = strings.Cut(v, "-")
	for i, p := range strings.SplitN(v, ".", len(out)) {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}
