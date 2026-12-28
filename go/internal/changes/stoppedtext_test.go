package changes

import (
	"testing"

	"nestbox/internal/ipc"
)

func TestStoppedTextSaysHowTheServiceStoppedLast(t *testing.T) {
	refused, one := ipc.ExitStartRefused, 1
	for want, p := range map[string]ipc.ServiceProc{
		"the service stopped 3 times, the last time its program could not be started": {ExitCode: &refused},
		"the service stopped 3 times, last exit status 1":                             {ExitCode: &one},
		"the service stopped 3 times":                                                 {Signal: "killed"},
	} {
		if got := stoppedText(3, p); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
