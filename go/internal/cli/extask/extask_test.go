package extask

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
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
func show(t *testing.T, m *manifest.Manifest, x *extform.Installed, keys string) (a Answers, ok bool, last, all string) {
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
	if a.Settings["dir"] != "/home/u/notes" || !reflect.DeepEqual(a.Allowed["add"], extform.Allowed{All: true}) || len(a.Allowed) != 1 {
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
	x := &extform.Installed{Name: "notes", Manifest: m, Record: extform.Record{
		Settings: map[string]string{"dir": "/home/u/old"}, Allowed: map[string]extform.Allowed{"add": {Folders: []string{"web"}}}}}
	_, _, last, _ := show(t, m, x, esc)
	if !strings.Contains(last, "❯ Where to keep the notes  ~/old\n  Claude can add a note    only in web\n\n  Save\n") {
		t.Errorf("set:\n%s", last)
	}
	_, _, _, last = show(t, m, x, enter+esc)
	if !strings.Contains(last, "Files already in ~/old stay there; they are not moved.") {
		t.Errorf("a path changed:\n%s", last)
	}
	a, ok, _, _ := show(t, m, x, down+enter+down+enter+down+enter)
	if !ok || a.Settings["dir"] != "/home/u/old" || !reflect.DeepEqual(a.Allowed["add"], extform.Allowed{}) {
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
	x := &extform.Installed{Name: "notes", Manifest: m, Record: extform.Record{
		Settings: map[string]string{"title": "/home/u/a"}, Allowed: map[string]extform.Allowed{}}}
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
		x := &extform.Installed{Name: "pinger", Manifest: m}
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
	// What does not work while it is off stands on that page, where the manifest says it.
	if strings.Contains(drawn, "While it is off") {
		t.Errorf("without a word of the manifest:\n%s", drawn)
	}
	m.Service.Without = "messages from the server do not arrive"
	if _, _, drawn := menuOf(true, enter+down+enter+down+enter); !strings.Contains(strings.Join(strings.Fields(drawn), " "), "No stops it and keeps it stopped until yes. While it is off: messages from the server do not arrive.") {
		t.Errorf("the page:\n%s", drawn)
	}
	if a, _, drawn := menuOf(false, enter); a.ServiceOff != nil || strings.Contains(drawn, "background service") {
		t.Errorf("a menu that does not ask shows it: %+v\n%s", a, drawn)
	}
	var out strings.Builder
	Describe(textfmt.New(&out, textfmt.Plain, 100), "pinger", extform.Source{Kind: extform.FromFolder}, m, nil, "~/pinger", "",
		func(manifest.Command) string { return "" })
	if !strings.Contains(out.String(), "A background service runs all the time and starts with nestbox.") ||
		strings.Contains(out.String(), "none needed") {
		t.Errorf("add shows:\n%s", out.String())
	}
	if strings.Contains(out.String(), "off at first") {
		t.Errorf("of one that is on, add shows:\n%s", out.String())
	}
	out.Reset()
	m.Service.OffAtFirst = true
	Describe(textfmt.New(&out, textfmt.Plain, 100), "pinger", extform.Source{Kind: extform.FromFolder}, m, nil, "~/pinger", "",
		func(manifest.Command) string { return "" })
	if !strings.HasSuffix(out.String(), "\nPermissions\n  A background service runs all the time and starts with nestbox.\nIts background service: off at first\n") {
		t.Errorf("of one that is off at first, add shows:\n%s", out.String())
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
	x := &extform.Installed{Name: "notes", Manifest: old, Record: extform.Record{Settings: map[string]string{"dir": "/home/u/n"},
		Allowed: map[string]extform.Allowed{"add": {}}}}
	g := extform.Gain(x, old, m)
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
	if g := extform.Gain(y, m, m); g.Service || len(g.Labels) != 1 { // the token, which has no value
		t.Errorf("asked again: %+v", g)
	}
}

// An extension that sends messages has them come in as chosen: each row only with the ways
// that take it, and what nestbox says of the choice below the rows.
func TestHowTheMessagesComeInIsChosen(t *testing.T) {
	m, err := manifest.Parse([]byte(extdir.Head("chat", "1.0.0", "b")+`,
		"messages": {"send": "what others write"}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	var asked [][]string
	run := func(now extform.DeliveryShown, keys string) (Answers, bool, string, string) {
		var drawn strings.Builder
		asked = nil
		k := Asker{Home: "/home/u", Dir: "/home/u", Folders: []string{"entry", "web", "docs"}, Keys: strings.NewReader(keys), Screen: textfmt.NewScreen(&drawn, 200)}
		k.Deliver = func(folders []string, shown *extform.DeliveryShown, do *decl.ListDo) (extform.DeliveryReply, error) {
			asked = append(asked, folders)
			d, err := coretest.Delivery(*shown, do, "web/1")
			d.Says = []string{"Each turn uses usage."}
			return d, err
		}
		k.Now, _ = coretest.Delivery(now, nil, "web/1")
		a, ok := k.Menu("chat", m, nil)
		frames := strings.Split(drawn.String(), "\r\x1b[J")
		plain := func(s string) string {
			return strings.ReplaceAll(regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(s, ""), "\r\n", "\n")
		}
		return a, ok, plain(frames[len(frames)-2]), plain(drawn.String())
	}
	none := extform.DeliveryShown{}
	folders := up + up + up + enter + down + " " + enter // web
	scheduled := down + enter + down + down + down + enter
	a, ok, last, all := run(none, folders+scheduled+down+enter+down+enter+down+enter+down+enter+down+down+enter)
	if want := (extform.DeliveryWay{Way: "scheduled", Timing: map[string]any{"every": "1h"}, Session: "web/1"}); !ok || !reflect.DeepEqual(a.Delivery.Shown.DeliveryWay, want) ||
		!strings.Contains(last, "Message delivery   Scheduled\n  Delivery timing    Every hour\n  Session            web/1\n") {
		t.Fatalf("scheduled: %v %+v\n%s", ok, a.Delivery.Shown, last)
	}
	if !reflect.DeepEqual(a.Delivery.Shown.Picked, []string{"way", "timing", "session"}) || len(asked) != 4 || !reflect.DeepEqual(asked[0], []string{"web"}) {
		t.Errorf("picked %v, asked of %v", a.Delivery.Shown.Picked, asked)
	}
	if !strings.Contains(all, "each turn uses usage and reads the session's whole context") || !strings.Contains(all, "\n  Each turn uses usage.\n") {
		t.Errorf("not said what it costs:\n%s", all)
	}
	a, _, last, _ = run(none, folders+scheduled+enter+down+enter+down+down+down+enter)
	if a.Delivery.Shown.Way != "ask_first" || a.Delivery.Shown.Timing != nil || strings.Contains(last, "Delivery timing") {
		t.Fatalf("ask first: %+v\n%s", a, last)
	}
	// What differs is shown and is no choice.
	differ := extform.DeliveryShown{Differs: []string{"way"}}
	a, _, last, all = run(differ, folders+down+down+down+enter)
	if len(a.Delivery.Shown.Picked) != 0 || !strings.Contains(last, "Message delivery   differs by folder") || strings.Contains(all, "❯ differs by folder") {
		t.Errorf("left alone: %+v\n%s", a.Delivery.Shown, all)
	}
	if a, _, _, _ = run(differ, folders+down+enter+down+enter+down+down+down+enter); a.Delivery.Shown.Way != "next_turn" || len(a.Delivery.Shown.Differs) != 0 {
		t.Errorf("picked for all: %+v", a.Delivery.Shown)
	}
}
