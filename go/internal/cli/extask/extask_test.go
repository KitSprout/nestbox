package extask

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

const (
	up    = "\x1b[A"
	down  = "\x1b[B"
	enter = "\r"
	esc   = "\x1b"
)

func manifestOf(t *testing.T, settings string) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Parse([]byte(extdir.Head("notes", "1.0.0", "keep notes")+`, "settings": [`+settings+`],
		"commands": [{"name": "list", "kind": "query", "brief": "list notes", "run": ["sh"]},
		{"name": "add", "kind": "action", "brief": "add a note", "run": ["sh"]}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

const notesSettings = `{"key": "dir", "ask": "Where to keep the notes", "type": "path", "default": "~/notes"}`

// show runs the menu on the keys and gives the answers, the last screen
// drawn and every screen drawn, without their escape codes.
func show(t *testing.T, m *manifest.Manifest, x *extension.Installed, keys string) (a Answers, ok bool, last, all string) {
	t.Helper()
	var drawn strings.Builder
	k := Asker{Home: "/home/u", Dir: "/home/u/here", Folders: []string{"entry", "web", "docs"},
		Keys: strings.NewReader(keys), Screen: textfmt.NewScreen(&drawn, 80)}
	a, ok = k.Menu("notes", m, x)
	frames := strings.Split(drawn.String(), "\r\x1b[J")
	if len(frames) < 3 || !strings.HasSuffix(drawn.String(), "\r\x1b[J\x1b[?25h") {
		t.Fatalf("the menu was not drawn and taken away: %q", drawn.String())
	}
	plain := func(s string) string {
		return strings.ReplaceAll(regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(s, ""), "\r\n", "\n")
	}
	return a, ok, plain(frames[len(frames)-2]), plain(drawn.String())
}

func TestOneEnterAddsWithTheDefaults(t *testing.T) {
	a, ok, last, _ := show(t, manifestOf(t, notesSettings), nil, enter)
	want := `  Where to keep the notes  ~/notes
  Claude can add a note    yes

❯ Add notes
  Cancel

↑↓ move · Enter change or choose · Esc cancel
`
	if !ok || last != want {
		t.Errorf("%v\n%s\nwant\n%s", ok, last, want)
	}
	if a.Settings["dir"] != "/home/u/notes" || !reflect.DeepEqual(a.Allowed["add"], extension.Allowed{All: true}) || len(a.Allowed) != 1 {
		t.Errorf("answers: %+v", a)
	}
}

func TestEscAndCtrlCAndTheEndOfTheKeysCancel(t *testing.T) {
	for name, keys := range map[string]string{"esc": esc, "ctrl-c": up + up + "\x03", "end": up, "cancel": down + enter} {
		if _, ok, _, _ := show(t, manifestOf(t, notesSettings), nil, keys); ok {
			t.Errorf("%s: not cancelled", name)
		}
	}
}

func TestAValueIsTypedAndCheckedAndClaudeIsLetInSomeFolders(t *testing.T) {
	m := manifestOf(t, `{"key": "dir", "ask": "Where", "type": "path"}, {"key": "port", "ask": "Port", "type": "number", "default": 80},
		{"key": "lan", "ask": "Open it?", "type": "switch"}, {"key": "mode", "ask": "Mode", "choices": ["a", "b"], "optional": true}`)
	// Adding without a value of its own: the menu says so and goes to it.
	_, _, last, _ := show(t, m, nil, enter+esc)
	if !strings.Contains(last, "  Where needs a value first.\n") || !strings.Contains(last, "❯ Where") || !strings.Contains(last, "needs a value") {
		t.Errorf("without a value:\n%s", last)
	}
	keys := enter + enter + "my \u7b46\u8a18" + "x\x7f" + enter + // Where: typed, a character taken back, then a CJK folder name
		down + enter + "\x7f\x7fx" + enter + // Port: not a number, so the screen stays
		"\x7f8080" + enter +
		down + enter + // Open it?: turned on
		down + enter + down + enter + // Mode: from none down to a
		down + enter + down + enter + " " + down + down + " " + enter + // Claude: only in entry and docs
		down + enter
	a, ok, _, _ := show(t, m, nil, keys)
	if !ok || a.Settings["dir"] != "/home/u/here/my \u7b46\u8a18" || a.Settings["port"] != "8080" || a.Settings["lan"] != manifest.On || a.Settings["mode"] != "a" {
		t.Errorf("%v settings %+v", ok, a.Settings)
	}
	if got := a.Allowed["add"]; got.All || strings.Join(got.Folders, ",") != "entry,docs" {
		t.Errorf("allowed %+v", got)
	}
	_, _, _, last = show(t, m, nil, enter+enter+"x"+enter+down+enter+"\x7f\x7fx"+enter)
	if !strings.Contains(last, `"x" is not a number.`) {
		t.Errorf("a wrong number:\n%s", last)
	}
}

func TestSetStartsWithThePresentValuesAndSaysFilesAreNotMoved(t *testing.T) {
	m := manifestOf(t, notesSettings)
	x := &extension.Installed{Name: "notes", Manifest: m, Record: extension.Record{
		Settings: map[string]string{"dir": "/home/u/old"}, Allowed: map[string]extension.Allowed{"add": {Folders: []string{"web"}}}}}
	_, _, last, _ := show(t, m, x, esc)
	if !strings.Contains(last, "❯ Where to keep the notes  ~/old\n  Claude can add a note    only in web\n\n  Save\n") {
		t.Errorf("set:\n%s", last)
	}
	_, _, _, last = show(t, m, x, enter+esc)
	if !strings.Contains(last, "Files already in ~/old stay there; they are not moved.") {
		t.Errorf("a path changed:\n%s", last)
	}
	a, ok, _, _ := show(t, m, x, down+enter+down+enter+down+enter)
	if !ok || a.Settings["dir"] != "/home/u/old" || !reflect.DeepEqual(a.Allowed["add"], extension.Allowed{}) {
		t.Errorf("Claude not let: %v %+v", ok, a)
	}
	// Ticking nothing does not take the folders away.
	_, _, _, last = show(t, m, x, down+enter+enter+down+" "+enter+esc+esc)
	if !strings.Contains(last, "Tick a folder with Space first") {
		t.Errorf("nothing ticked:\n%s", last)
	}
}

func TestDefaultsSayWhatHasNoValue(t *testing.T) {
	k := Asker{Home: "/home/u", Dir: "/home/u"}
	a, missing := k.Defaults(manifestOf(t, notesSettings+`, {"key": "token", "ask": "The token", "type": "text"}, {"key": "lan", "ask": "Open", "type": "switch"}`))
	if strings.Join(missing, ",") != "The token" || a.Settings["dir"] != "/home/u/notes" || a.Settings["lan"] != manifest.Off {
		t.Errorf("%v %+v", missing, a)
	}
	rows := k.Rows(manifestOf(t, notesSettings), a)
	if len(rows) != 2 || rows[0] != [2]string{"Where to keep the notes", "~/notes"} || rows[1] != [2]string{"Claude can add a note", "yes"} {
		t.Errorf("rows %v", rows)
	}
}

func TestAnUnchangedTextIsKeptAsItWasEvenWhenItLooksLikeAPath(t *testing.T) {
	m := manifestOf(t, `{"key": "title", "ask": "Title", "default": "x"}`)
	x := &extension.Installed{Name: "notes", Manifest: m, Record: extension.Record{
		Settings: map[string]string{"title": "/home/u/a"}, Allowed: map[string]extension.Allowed{}}}
	a, ok, _, _ := show(t, m, x, enter+enter+down+down+enter)
	if !ok || a.Settings["title"] != "/home/u/a" {
		t.Errorf("%v %+v", ok, a.Settings)
	}
}

func TestSetTurnsTheBackgroundServiceOffAndAddNamesIt(t *testing.T) {
	m, err := manifest.Parse([]byte(extdir.Head("pinger", "1.0.0", "keep in touch")+`,
		"service": {"run": ["sh"]}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	menuOf := func(service bool, keys string) (Answers, bool, string) {
		var drawn strings.Builder
		k := Asker{Home: "/home/u", Keys: strings.NewReader(keys), Screen: textfmt.NewScreen(&drawn, 80), Service: service}
		x := &extension.Installed{Name: "pinger", Manifest: m}
		a, ok := k.Menu("pinger", m, x)
		return a, ok, regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(drawn.String(), "")
	}
	a, ok, drawn := menuOf(true, enter+down+enter+down+enter)
	if !ok || a.ServiceOff == nil || !*a.ServiceOff || !strings.Contains(drawn, "Runs its background service  yes") ||
		!strings.Contains(drawn, "Does its background service run?") {
		t.Fatalf("%v %+v\n%s", ok, a, drawn)
	}
	if rows := (Asker{}).Rows(m, a); len(rows) != 1 || rows[0] != [2]string{"Runs its background service", "no"} {
		t.Errorf("rows %v", rows)
	}
	if a, _, drawn := menuOf(false, enter); a.ServiceOff != nil || strings.Contains(drawn, "background service") {
		t.Errorf("a menu that does not ask shows it: %+v\n%s", a, drawn)
	}
	var out strings.Builder
	Describe(textfmt.New(&out, textfmt.Plain, 100), "pinger", extension.Source{Kind: extension.FromFolder}, m, nil, "~/pinger", "",
		func(manifest.Command) string { return "" })
	if !strings.Contains(out.String(), "A background service runs all the time and starts with nestbox.") ||
		strings.Contains(out.String(), "none needed") {
		t.Errorf("add shows:\n%s", out.String())
	}
}

// The menu of an update has the rows alone that it brings, with what adding gives.
func TestTheMenuOfAnUpdateHasWhatIsNewAlone(t *testing.T) {
	old := manifestOf(t, notesSettings)
	m, err := manifest.Parse([]byte(extdir.Head("notes", "1.1.0", "keep notes")+`,
		"settings": [`+notesSettings+`, {"key": "token", "ask": "The token"}],
		"commands": [{"name": "add", "kind": "action", "brief": "add a note", "run": ["sh"]}, {"name": "drop", "kind": "action", "brief": "drop a note", "run": ["sh"]}],
		"service": {"run": ["sh"]}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	x := &extension.Installed{Name: "notes", Manifest: old, Record: extension.Record{Settings: map[string]string{"dir": "/home/u/n"},
		Allowed: map[string]extension.Allowed{"add": {}}}}
	g := extension.Gain(x, old, m)
	if strings.Join(g.Labels, ", ") != "Claude can drop a note, Runs its background service, The token" || !g.Service {
		t.Fatalf("%+v", g)
	}
	var drawn strings.Builder
	k := Asker{Home: "/home/u", Keys: strings.NewReader(enter + enter + "s3" + enter + down + down + enter + down + enter + down + enter), Screen: textfmt.NewScreen(&drawn, 80),
		Service: true, Gains: true, New: g.Labels, Done: "Update notes"}
	a, ok := k.Menu("notes", m, x.With(m, g.Record))
	if !ok || a.Settings["token"] != "s3" || a.Settings["dir"] != "/home/u/n" || !a.Allowed["drop"].All || a.Allowed["add"].All || !*a.ServiceOff {
		t.Errorf("%v %+v", ok, a)
	}
	if strings.Contains(drawn.String(), "Claude can add a note") || strings.Contains(drawn.String(), "Where to keep") {
		t.Errorf("the menu shows more:\n%s", drawn.String())
	}
	y := x.With(m, g.Record)
	if g := extension.Gain(y, m, m); g.Service || len(g.Labels) != 1 { // the token, which has no value
		t.Errorf("asked again: %+v", g)
	}
}

// An extension that sends messages has them come in as chosen: Scheduled alone has a
// timing, which starts at every 30 minutes; what costs a turn says so, and where a
// folder's mode stops it.
func TestMessageDeliveryAndItsTimingAreChosen(t *testing.T) {
	m, err := manifest.Parse([]byte(extdir.Head("chat", "1.0.0", "b")+`,
		"messages": {"send": "what others write"}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	run := func(keys string) (Answers, bool, string, string) {
		var drawn strings.Builder
		k := Asker{Home: "/home/u", Dir: "/home/u", Folders: []string{"entry", "web", "docs"}, Halts: []string{"web"},
			Refuses: []string{"docs"}, Keys: strings.NewReader(keys), Screen: textfmt.NewScreen(&drawn, 200)}
		a, ok := k.Menu("chat", m, nil)
		frames := strings.Split(drawn.String(), "\r\x1b[J")
		plain := func(s string) string {
			return strings.ReplaceAll(regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(s, ""), "\r\n", "\n")
		}
		return a, ok, plain(frames[len(frames)-2]), plain(drawn.String())
	}
	folders := up + up + up + enter + down + " " + enter // web
	scheduled := down + enter + down + down + down + enter
	a, ok, last, all := run(folders + scheduled + down + enter + down + enter + down + down + enter)
	if !ok || a.Delivery != "scheduled" || a.Every != "1h" || !strings.Contains(last, "Message delivery   scheduled\n  Delivery timing    every hour\n") {
		t.Fatalf("scheduled: %v %+v\n%s", ok, a, last)
	}
	for _, said := range []string{"Every 30 minutes", "Each delivery spends one turn of usage.",
		"The sessions of web start in default mode, where a turn of its own stops at the first permission question."} {
		if !strings.Contains(strings.Join(strings.Fields(all), " "), said) {
			t.Errorf("not said: %q", said)
		}
	}
	if strings.Contains(all, "of docs") {
		t.Error("a folder it does not send to was named")
	}
	a, _, last, _ = run(folders + scheduled + enter + down + enter + down + down + enter)
	if a.Delivery != "ask_first" || a.Every != "" || strings.Contains(last, "Delivery timing") {
		t.Fatalf("ask first: %+v\n%s", a, last)
	}
	a, _, last, _ = run(folders + down + enter + down + enter + down + down + enter)
	if a.Delivery != "next_turn" || !a.Rechosen || strings.Contains(last, "Delivery timing") {
		t.Fatalf("next turn: %+v\n%s", a, last)
	}
	// Sent to docs, whose sessions start in dontAsk, the choice says so.
	_, _, _, all = run(up + up + up + enter + down + down + " " + enter + down + enter + esc + esc)
	if !strings.Contains(strings.Join(strings.Fields(all), " "), "The sessions of docs start in dontAsk mode, which denies the question, "+
		"so with Ask first they come in when you next speak there.") {
		t.Error("the dontAsk folder is not named")
	}
}

// An installed extension's menu starts with how its messages come in now.
func TestTheMenuStartsWithHowTheMessagesComeInNow(t *testing.T) {
	k := Asker{Ways: map[string]extension.DeliveryWay{"entry": {Way: "scheduled", Every: "1h"}, "web": {Way: "ask_first"}, "docs": {Way: "manual"}}}
	if d, e := k.Present([]string{"web"}); d != "ask_first" || e != "" {
		t.Errorf("into web, whatever the entry has: %q %q", d, e)
	}
	if d, _ := k.Present([]string{"docs"}); d != Manual {
		t.Errorf("not into docs: %q", d)
	}
	k.Ways["notes"] = extension.DeliveryWay{Way: "scheduled", Every: "30m"}
	k.Ways["api"] = extension.DeliveryWay{Way: "scheduled", Every: "1h"}
	for _, folders := range [][]string{{"docs", "entry"}, {"entry", "docs"}, {"entry", "notes"}, {"web", "none"}} {
		if d, e := k.Present(folders); d != Differs || e != "" {
			t.Errorf("not the same in %v: %q %q", folders, d, e)
		}
	}
	if d, e := k.Present([]string{"entry", "api"}); d != "scheduled" || e != "1h" {
		t.Errorf("the same in both: %q %q", d, e)
	}
	if d, _ := k.Present(nil); d != Manual {
		t.Errorf("without a folder: %q", d)
	}
}
