package ipc

import "testing"

func TestEndReason(t *testing.T) {
	code := func(n int) *int { return &n }
	for want, p := range map[string]ServiceProc{
		"start_refused": {ExitCode: code(ExitStartRefused)}, "exit 0": {ExitCode: code(0)}, "exit 69": {ExitCode: code(69)},
		"signal killed": {Signal: "killed"}, "": {State: StateHeld},
	} {
		if got := p.EndReason(); got != want {
			t.Errorf("%+v: %q, want %q", p, got, want)
		}
	}
}
