package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
)

func ownerLine(session, organization string) string {
	return `{"type":"session-owner","accountUuid":"u","organizationUuid":"` + organization + `","via":"login","sessionId":"` + session + `"}`
}

func TestTheOwnerOfASessionIsTheFirstThatItsOwnTranscriptNames(t *testing.T) {
	t.Parallel()
	const said = `{"type":"user","message":{"role":"user","content":"hello"},"sessionId":"s1"}`
	long := `{"type":"user","message":{"role":"user","content":"` + strings.Repeat("x", 100<<10) + ownerQuote + `"},"sessionId":"s1"}`
	much := strings.Repeat(said+"\n", (titleTail/len(said))+10)
	for name, c := range map[string]struct {
		text, want string
	}{
		"in the second line":                          {`{"type":"custom-title","customTitle":"a","sessionId":"s1"}` + "\n" + ownerLine("s1", "acme") + "\n" + said + "\n", "acme"},
		"again, and later another one":                {ownerLine("s1", "acme") + "\n" + said + "\n" + ownerLine("s1", "acme") + "\n" + ownerLine("s1", "other") + "\n", "acme"},
		"after those of an earlier session":           {ownerLine("s0", "other") + "\n" + said + "\n" + ownerLine("s1", "acme") + "\n", "acme"},
		"only of an earlier session":                  {ownerLine("s0", "other") + "\n" + said + "\n", ""},
		"after a line of 100 KiB":                     {long + "\n" + ownerLine("s1", "acme") + "\n", "acme"},
		"only near the end of a long one":             {much + ownerLine("s1", "acme") + "\n" + said + "\n", "acme"},
		"only in the middle of a long one":            {much + ownerLine("s1", "acme") + "\n" + much, ""},
		"near the end, first without an organisation": {much + ownerLine("s1", "") + "\n" + ownerLine("s1", "acme") + "\n", "acme"},
		"none, as before the record":                  {said + "\n", ""},
		"cut in the record":                           {ownerLine("s1", "acme")[:60], ""},
		"the record without its line's end":           {ownerLine("s1", "acme"), ""},
		"no organisation, and later one":              {ownerLine("s1", "") + "\n" + ownerLine("s1", "acme") + "\n", "acme"},
		"no organisation":                             {ownerLine("s1", "") + "\n" + said + "\n", ""},
		"an organisation of another type":             {`{"type":"session-owner","organizationUuid":7,"sessionId":"s1"}` + "\n", ""},
		"a prompt that writes of the record":          {`{"type":"user","message":{"content":"session-owner organizationUuid"},"organizationUuid":"other","sessionId":"s1"}` + "\n", ""},
		"empty":                                       {"", ""},
		"no text":                                     {"\x00\x01\xff\n\n\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "s1.jsonl")
			if err := os.WriteFile(path, []byte(c.text), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := OwnerOf(path); got != claudecli.HashID(c.want) {
				t.Errorf("%q, want the hash of %q", got, c.want)
			}
		})
	}
	if got := OwnerOf(filepath.Join(t.TempDir(), "gone.jsonl")); got != "" {
		t.Errorf("one that is gone: %q", got)
	}
	if got := OwnerOf(t.TempDir()); got != "" {
		t.Errorf("a folder: %q", got)
	}
	if got := OwnerOf(""); got != "" {
		t.Errorf("no path: %q", got)
	}
}

// ownerQuote is a record as a text inside another line has it.
const ownerQuote = `{\"type\":\"session-owner\",\"organizationUuid\":\"other\",\"sessionId\":\"s1\"}`
