package coredecl

import (
	"errors"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/logx"
)

func TestAFailedCheckHasACodeOfItsOwnOrTheCommonOne(t *testing.T) {
	t.Parallel()
	err := errors.New("x")
	for want, err := range map[string]error{api.ReasonCheckFailed: err, api.ReasonFetchFailed: logx.Code(err, "fetch_failed"), api.ReasonNoSpace: logx.Code(err, "no_space")} {
		if got := CheckFailure(err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
	if got := CheckFailure(logx.Code(err, "kill_failed")); got != api.ReasonCheckFailed {
		t.Errorf("a code of another kind: %q", got)
	}
}
