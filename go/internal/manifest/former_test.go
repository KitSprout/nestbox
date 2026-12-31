package manifest

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// former are the examples of 0.4.1 as that version had them, on interface 1.
func former(t *testing.T, name string) string {
	t.Helper()
	return string(sample(t, 1, name))
}

// One that is written for interface 1 is refused with that one line, whatever else is in it,
// and its version and purpose are told all the same.
func TestWhatIsWrittenForInterface1IsRefusedAndSaysWhatItIs(t *testing.T) {
	names := samples(t, 1)
	if !slices.Equal(names, []string{"jobs", "notes", "post-report", "sample"}) {
		t.Fatalf("the samples of interface 1: %q", names)
	}
	for _, name := range names {
		_, err := Parse([]byte(former(t, name)), "0.5.0")
		var me *ManifestError
		if !errors.As(err, &me) || err.Error() != "interface 1 is not served by this version" || !me.Rests || !me.Former || me.Version != "1.0.0" || me.Brief == "" {
			t.Errorf("%s: %v, %+v", name, err, me)
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, File), []byte(former(t, name)), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := Check(dir, ThisHost("0.5.0")); r.OK() || !r.Former || len(r.Problems) != 1 {
			t.Errorf("%s: the check says %+v", name, r)
		}
	}
}

// A byte order mark, with which some editors begin a file, makes no difference to whoever
// reads the text: the file, and what is kept of it.
func TestAByteOrderMarkMakesNoDifference(t *testing.T) {
	const mark = "\xef\xbb\xbf"
	relay, err := os.ReadFile("../../../examples/extensions/relay/" + File)
	if err != nil {
		t.Fatal(err)
	}
	type read struct {
		parsed, former *Manifest
		takes          []Take
		carries        *Inbox
		number         int
		sends          bool
		version, brief string
	}
	of := func(text string) (r read) {
		r.parsed, _ = Parse([]byte(text), "0.5.0")
		r.former = Former(text)
		r.takes, r.carries, r.number = TakenUp(text)
		r.sends = TakenUpSends(text)
		r.version, r.brief = Said([]byte(text))
		return r
	}
	now, before := of(string(relay)), of(former(t, "notes"))
	if now.parsed == nil || now.carries == nil || len(now.takes) == 0 || !now.sends || now.brief == "" || before.former == nil || before.number != 1 {
		t.Fatalf("read of them: %+v, %+v", now, before)
	}
	if got := of(mark + string(relay)); !reflect.DeepEqual(got, now) {
		t.Errorf("relay, with the mark: %+v\nwithout: %+v", got, now)
	}
	if got := of(mark + former(t, "notes")); !reflect.DeepEqual(got, before) {
		t.Errorf("notes of interface 1, with the mark: %+v\nwithout: %+v", got, before)
	}
}

// What the user agreed to for such an extension is still known: what it takes, in the words of
// the contract, and what it is held against at its update.
func TestWhatWasAgreedToForInterface1IsStillRead(t *testing.T) {
	const takes = `{"interface": 1, "name": "ci", "messages": {"send": "news", "subscribe": [{"kind": "message", "from": "web", "label": ["a", "b"], "run": ["./x.sh"], "timeout": "30s"},
		{"kind": "reply", "run": ["./x.sh"]}, {"kind": "status", "run": ["./y.sh", "1"]}, {"kind": "zebra", "run": ["./x.sh"]}]},
		"commands": [{"name": "go", "kind": "action", "brief": "go on", "run": ["sh"]}]}`
	want := []Take{{Kind: TakesMessage, From: []string{"web"}, Label: []string{"a", "b"}, Run: []string{"./x.sh"}, Timeout: 30 * time.Second}, {Kind: TakesReply, Run: []string{"./x.sh"}},
		{Kind: TakesState, State: []string{StateRead, StateExpired}, Run: []string{"./y.sh", "1"}}}
	got, in, number := TakenUp(takes)
	if !reflect.DeepEqual(got, want) || in != nil || number != 1 || !TakenUpSends(takes) {
		t.Errorf("it takes %+v, %+v, %d", got, in, number)
	}
	m := Former(takes)
	if m == nil || m.Interface != 1 || m.Messages.Send != "news" || !reflect.DeepEqual(m.Messages.Subscribe, want) || len(m.Commands) != 1 || m.Commands[0].Kind != Action {
		t.Errorf("read as %+v", m)
	}
	// A record names the entries in the words of then.
	record := []Take{{Kind: TakesMessage, Label: []string{"a"}, Run: []string{"./x.sh"}, Timeout: time.Minute}, {Kind: "status", Run: []string{"./y.sh"}}}
	got, _, number = TakenUp(FormerText(record))
	if number != 1 || len(got) != 2 || !reflect.DeepEqual(got[0], record[0]) || got[1].Kind != TakesState || got[1].Run[0] != "./y.sh" {
		t.Errorf("of a record: %+v, %d", got, number)
	}
	for _, text := range []string{``, `{`, `[]`, `{"interface": 2, "messages": {"send": "s"}}`, `{"interface": 3}`, `{"messages": {}}`} {
		if m := Former(text); m != nil {
			t.Errorf("%s is read as %+v", text, m)
		}
	}
	if got, _, number := TakenUp(`{"interface": 1, "messages": 3}`); got != nil || number != 1 {
		t.Errorf("messages that do not read: %+v %d", got, number)
	}
	if m := Former(`{"interface": 1, "messages": {"subscribe": "all"}, "commands": 1}`); m == nil || m.Messages == nil || len(m.Messages.Subscribe)+len(m.Commands) > 0 {
		t.Errorf("fields that do not read: %+v", m)
	}
	if !strings.Contains(FormerText(nil), `"subscribe":[]`) {
		t.Errorf("without entries: %s", FormerText(nil))
	}
}
