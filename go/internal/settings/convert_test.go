package settings_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/settings"
)

func TestAFileOfTheFormerFormIsNotReadUntilItIsConverted(t *testing.T) {
	old := "schema = 1\nhost_name = \"studio\"\n"
	s, rep := registry(t).Parse(files(old, "", ""))
	if s != nil || len(rep.Problems) != 1 || rep.Problems[0].Newer || !strings.Contains(rep.Problems[0].Reason, "an earlier nestbox") {
		t.Fatalf("problems %v", rep.Problems)
	}
	now, _, err := settings.Convert(settings.HostFile, []byte(old), 1)
	if err != nil {
		t.Fatal(err)
	}
	if s, rep := registry(t).Parse(files(string(now), "", "")); s == nil {
		t.Errorf("converted: %v", rep.Problems)
	}
}

const bom = "\xef\xbb\xbf"

func TestAConversionChangesTheFormatVersionAndNothingElse(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"on the first line", "schema = 1\n# mine\n[update]\nclaude=\"off\" # kept\n", "schema = 2\n# mine\n[update]\nclaude=\"off\" # kept\n"},
		{"as someone wrote it", "# mine\n\n  \"schema\"  =  1   # the form\nhost_name = 'a'", "# mine\n\n  \"schema\"  =  2   # the form\nhost_name = 'a'"},
		{"not stated", "# mine\nhost_name = \"a\"\n", "schema = 2\n# mine\nhost_name = \"a\"\n"},
		{"not stated, lines of another system", "# mine\r\n[update]\r\nschema = 1\r\n", "schema = 2\r\n# mine\r\n[update]\r\nschema = 1\r\n"},
		{"empty", "", "schema = 2\n"},
		{"after a byte order mark", bom + "schema = 1\nhost_name = \"a\"\n", bom + "schema = 2\nhost_name = \"a\"\n"},
		{"after a byte order mark, not stated", bom + "# mine\n", bom + "schema = 2\n# mine\n"},
		{"in a form's odd clothes", "'schema' = 0x1\n", "'schema' = 2\n"},
	} {
		got, _, err := settings.Convert(settings.HostFile, []byte(c.in), 1)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: %q, want %q (%v)", c.name, got, c.want, err)
		}
		if form, err := settings.FormatOf(got); err != nil || form != 2 {
			t.Errorf("%s: the result states form %d: %v", c.name, form, err)
		}
	}
	for name, in := range map[string]string{"no TOML": "schema = 1\nupdate = [\n", "another form": "schema = 7\n", "no number": "schema = \"1\"\n"} {
		if got, _, err := settings.Convert(settings.HostFile, []byte(in), 1); err == nil {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestACopyOfANewerFormGivesWayToTheOneKeptFromBefore(t *testing.T) {
	lay := layout.Layout{Data: t.TempDir()}
	if err := os.MkdirAll(lay.Confirmed(), 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(lay.Confirmed(), name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		b, ok, err := settings.ReadCopy(lay, settings.HostFile)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return "none"
		}
		return string(b)
	}
	former := settings.FormerCopy(settings.HostFile, settings.FormatVersion)
	if got := read(); got != "none" {
		t.Errorf("no copy: %q", got)
	}
	put(former, "schema = 2\n# former\n")
	if got := read(); got != "none" {
		t.Errorf("only a former copy: %q", got)
	}
	put("host.toml", "schema = 2\n")
	if got := read(); got != "schema = 2\n" {
		t.Errorf("a copy of this form: %q", got)
	}
	put("host.toml", "schema = 3\n")
	if got := read(); got != "schema = 2\n# former\n" {
		t.Errorf("a newer copy: %q", got)
	}
	if err := os.Remove(filepath.Join(lay.Confirmed(), former)); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != "schema = 3\n" {
		t.Errorf("a newer copy alone: %q", got)
	}
}
