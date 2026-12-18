package claudecli

// FailedExit reports whether a Claude Code process that ended with code
// counts as a failed run. A process nestbox interrupted (SIGINT) is not
// judged by its code: whether Claude Code exits non-zero on an interrupt
// has not been measured, so until it is, an interrupted exit never counts
// as a failure. Every judgement of a run's exit goes through here, so a
// measurement changes one place.
func FailedExit(code int, interrupted bool) bool {
	if interrupted {
		return false
	}
	return code != 0
}
