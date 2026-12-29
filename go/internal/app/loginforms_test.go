package app

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/usage"
)

// The full text of a list has the columns that its short text leaves out, from the
// command line and from the tool.
func TestTheFullTextOfTheUsageHistoryAddsWhichLoginWasRead(t *testing.T) {
	reply, err := os.ReadFile(filepath.Join(answersDir, "usage-history.reply.json"))
	if err != nil {
		t.Fatal(err)
	}
	header := func(args ...string) string {
		line, _, _ := strings.Cut(string(answerOf(t, reply, append([]string{"usage", "history"}, args...)...)), "\n")
		return line
	}
	const short, full = "ID  READ AT  TRIGGER  STATE  FIGURES", "ID  READ AT  TRIGGER  LOGIN  STATE  FIGURES"
	for _, c := range []struct {
		args []string
		want string
	}{{nil, short}, {[]string{"-v"}, full}, {[]string{"--verbose"}, full}, {[]string{"-v", "-q"}, "7"}} {
		if got := header(c.args...); got != c.want {
			t.Errorf("nestbox usage history %v begins with %q, want %q", c.args, got, c.want)
		}
	}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, offlineModules()...)
	if _, err := openRaw(t, h.Layout.DB()).Exec(`INSERT INTO usage_reads (read_at, trigger_kind, ok, reason) VALUES (?, 'record', 0, 'timeout')`, h.Clock.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for _, verbose := range []bool{false, true} {
		var text string
		h.Decode(h.Tool("web", "cse_a", usage.OpHistory, map[string]any{"verbose": verbose}), &text)
		if verbose != strings.HasPrefix(text, full) || verbose == strings.HasPrefix(text, short) || verbose != strings.Contains(text, "  default  unknown  ") {
			t.Errorf("the tool, verbose %v:\n%s", verbose, text)
		}
	}
}

// What a report says of a login, an account's reading and a limit is named as nestbox
// login and nestbox usage history name it.
func TestAReportNamesALoginAndAReadingAsTheirCommandsDo(t *testing.T) {
	for _, c := range []struct {
		command, below string // the rows' member, "" for the rows themselves
		of             any
	}{{"login", "", envelope.Login{}}, {"login", "expires", envelope.Expires{}},
		{"usage history", "", envelope.Reading{}}, {"usage history", "quotas", envelope.Quota{}}} {
		f, err := commandsNamed(c.command)[0].Form()
		if err != nil {
			t.Fatal(err)
		}
		fields := fieldAt(t, f.Fields, decl.Rows)
		if c.below != "" {
			fields = fieldAt(t, fields, c.below)
		}
		typ := reflect.TypeOf(c.of)
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			if !slices.ContainsFunc(fields, func(x decl.FormField) bool { return x.Name == name }) {
				t.Errorf("a row of nestbox %s has no %s in %q", c.command, name, c.below)
			}
		}
	}
}

func fieldAt(t *testing.T, fields []decl.FormField, name string) []decl.FormField {
	t.Helper()
	at := slices.IndexFunc(fields, func(x decl.FormField) bool { return x.Name == name })
	if at < 0 {
		t.Fatalf("no field %s", name)
	}
	return fields[at].Fields
}
