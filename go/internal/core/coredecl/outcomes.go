package coredecl

import (
	"nestbox/internal/api"
	"nestbox/internal/logx"
)

// CheckFailure is the code of a check that err ended.
func CheckFailure(err error) string {
	switch code := logx.CodeOf(err); code {
	case api.ReasonFetchFailed, api.ReasonNoSpace:
		return code
	}
	return api.ReasonCheckFailed
}
