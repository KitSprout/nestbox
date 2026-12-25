package claudecli

import (
	"context"
	"testing"
)

func TestWhereAFoldersTrustIsRecordedIsAskedOfClaudeCode(t *testing.T) {
	for name, c := range map[string]struct {
		printed string
		want    Trust
		fails   bool
	}{
		"in a repository":      {`{"trusted":false,"directory":"/s/web/docs","root":"/s/web","may_renew_sign_in":true}`, Trust{Root: "/s/web"}, false},
		"outside a repository": {`{"trusted":true,"directory":"/s/plain"}`, Trust{Trusted: true, Root: "/s/plain"}, false},
		"another form":         {`{"state":"trusted"}`, Trust{}, true},
		"no JSON":              {"Trusted.", Trust{}, true},
		"no such command":      {"", Trust{}, true},
	} {
		got, err := newTestCLI(t, fakeControl{Trust: c.printed}).WorkspaceTrust(context.Background(), t.TempDir())
		if got != c.want || (err != nil) != c.fails {
			t.Errorf("%s: %+v %v, want %+v", name, got, err, c.want)
		}
	}
}
