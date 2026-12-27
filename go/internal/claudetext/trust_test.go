package claudetext

import "testing"

func TestTheTrustInAFolderIsRead(t *testing.T) {
	t.Parallel()
	for out, want := range map[string]Trust{
		`{"trusted":false,"directory":"/s/web/docs","root":"/s/web"}`: {Root: "/s/web"},
		`{"trusted":true,"directory":"/s/plain"}`:                     {Trusted: true, Root: "/s/plain"},
	} {
		if got, err := ParseTrust([]byte(out)); err != nil || got != want {
			t.Errorf("%s: %+v %v", out, got, err)
		}
	}
	for out, want := range map[string]string{
		`{"state":"trusted"}`: "workspace-trust gave another form of answer",
		"Trusted.":            "workspace-trust: invalid character 'T' looking for beginning of value",
	} {
		if _, err := ParseTrust([]byte(out)); err == nil || err.Error() != want {
			t.Errorf("%s: %v", out, err)
		}
	}
}
