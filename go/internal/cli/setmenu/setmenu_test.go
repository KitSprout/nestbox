package setmenu

import (
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"nestbox/internal/cli/menu"
	"nestbox/internal/textfmt"
)

const (
	up    = "\x1b[A"
	down  = "\x1b[B"
	enter = "\r"
	esc   = "\x1b"
	back  = "\x7f"
)

func data() Data {
	of := func(prefix, from string) []Setting {
		return []Setting{
			{Key: prefix + "permission_mode", Form: "choice", Choices: []string{"default", "plan"}, Value: "default", From: "default", Under: "default", UnderFrom: "default", About: "The mode.", Nothing: "Claude Code's own"},
			{Key: "model", Form: "text", Claude: true, Value: "opus", From: "user settings", Under: "opus", UnderFrom: "user settings", About: "The model.", Nothing: "Claude Code's own"},
			{Key: "sandbox.enabled", Form: "switch", Claude: true, Value: "false", From: "default", Under: "false", UnderFrom: "default", About: "The sandbox."},
			{Key: prefix + "subscribe", Parent: "defaults.subscribe", Form: "words", Choices: []string{"direct", "messages", "events"}, Value: "messages", From: from, Under: "messages", UnderFrom: from, About: "What is brought in."},
			{Key: prefix + "messaging.scope_pairs", Form: "table", From: "default", UnderFrom: "default", About: "Pairs."},
			{Key: prefix + "capacity", Form: "text", Own: "4", Value: "4", Under: "8", UnderFrom: from, About: "The most sessions.", Nothing: "Claude Code's own"},
		}
	}
	return Data{Host: "studio", Settings: []Setting{
		{Key: "host_name", Form: "text", Value: "studio", Own: `"studio"`, Under: "box", UnderFrom: "default", About: "This host's name."},
		{Key: "update.claude", Form: "choice", Choices: []string{"auto", "off"}, Value: "auto", From: "default", Under: "auto", UnderFrom: "default", About: "The update mode."},
		{Key: "usage.record", Form: "switch", Value: "true", From: "default", Under: "true", UnderFrom: "default", About: "Keep readings."},
		{Key: "update.trial", Group: "Updates", Form: "text", Value: "10m", From: "default", Under: "10m", UnderFrom: "default", About: "How long a trial lasts."},
		{Key: "backup.schedule", Group: "Backup", Form: "text", Value: "03:30", From: "default", Under: "03:30", UnderFrom: "default", About: "The daily backup time."},
		{Key: "rules.dispatch", Group: "Messages", Form: "table", From: "default", UnderFrom: "default", About: "The rules."},
	}, Folders: []Folder{{Folder: "entry", Settings: of("entry.", "default")}, {Folder: "journal", Settings: of("folder.", "host default")}}}
}

// host stands in for the command: it takes a value unless it holds "wrong",
// and keeps what it is asked to save.
type host struct {
	asked   []Edits
	refuse  string
	looked  int
	quiet   string
	dropped []string
}

func (h *host) Parse(key, typed string) (string, error) {
	if strings.Contains(typed, "wrong") {
		return "", errors.New(key + ": \"" + typed + "\" does not fit")
	}
	if strings.HasSuffix(key, "subscribe") { // a list, as the settings files write it
		if typed == "" {
			return "[]", nil
		}
		return `["` + strings.ReplaceAll(typed, ", ", `", "`) + `"]`, nil
	}
	return `"` + typed + `"`, nil
}

// Look says that a yes is needed, but for the setting quiet.
func (h *host) Look(e Edits) (Plan, error) {
	h.looked++
	p := Plan{}
	for _, c := range e.Changes {
		p.Asks = p.Asks || c.Key != h.quiet
		p.Rows = append(p.Rows, Row{Folder: c.Folder, Key: c.Key, When: "now"})
	}
	if h.refuse != "" {
		return p, errors.New(h.refuse)
	}
	return p, nil
}

func (h *host) Propose(e Edits) (Plan, error) {
	h.asked = append(h.asked, e)
	if h.refuse != "" {
		return Plan{}, errors.New(h.refuse)
	}
	p := Plan{ID: "chg-1", Notes: []string{"Writes ~/a/.claude/settings.json."}}
	for _, c := range e.Changes {
		row := Row{Folder: c.Folder, Key: c.Key, When: "now"}
		if c.Path != "" {
			row.Key, row.When = c.Path, "in new sessions"
		}
		p.Rows = append(p.Rows, row)
	}
	return p, nil
}

func (h *host) Drop(id string) { h.dropped = append(h.dropped, id) }

// typing gives one key at each read, as a terminal does.
type typing []string

func typed(keys string) *typing {
	k := typing(regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z~]|(?s:.)`).FindAllString(keys, -1))
	return &k
}

func (k *typing) Read(p []byte) (int, error) {
	if len(*k) == 0 {
		return 0, io.EOF
	}
	n := copy(p, (*k)[0])
	*k = (*k)[1:]
	return n, nil
}

// run opens the menu on keys and gives the plan to carry out, with the last
// screen drawn and every screen drawn, without styles.
func run(t *testing.T, h *host, folder, keys string) (p *Plan, last, all string) {
	t.Helper()
	return runOn(t, h, data(), folder, keys)
}

func runOn(t *testing.T, h *host, d Data, folder, keys string) (p *Plan, last, all string) {
	t.Helper()
	var b strings.Builder
	s := textfmt.NewScreen(&b, 100)
	s.Size = func() (int, int) { return 100, 40 }
	p = Run(menu.New(typed(keys), s), d, folder, h)
	plain := func(s string) string {
		return strings.ReplaceAll(regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(s, ""), "\r\n", "\n")
	}
	frames := strings.Split(b.String(), "\r\x1b[J")
	return p, plain(frames[len(frames)-2]), plain(b.String())
}

func TestTheFirstScreenHasEverySettingWithItsValueAndWhereItComesFrom(t *testing.T) {
	_, last, _ := run(t, &host{}, "", esc)
	want := `Settings of studio

❯ host_name        studio
  update.claude    auto   (default)
  usage.record     true   (default)

  Folders
  entry            default · opus
  journal          default · opus

  Updates
  update.trial     10m    (default)

  Backup
  backup.schedule  03:30  (default)

  Messages
  rules.dispatch   -      (default)

  Save
  Cancel

  This host's name.



↑↓ move · type to search · Enter change or choose · Esc leave
`
	if last != want {
		t.Errorf("\n%s\nwant\n%s", last, want)
	}
}

func TestNothingChangedLeavesWithoutAsking(t *testing.T) {
	for name, keys := range map[string]string{"esc": esc, "cancel": up + enter, "save": up + up + enter, "ctrl-c": "\x03", "end": ""} {
		h := &host{}
		if p, _, _ := run(t, h, "", keys); p != nil || len(h.asked) != 0 {
			t.Errorf("%s: %+v %+v", name, p, h.asked)
		}
	}
}

func TestSeveralChangesAreSavedTogetherAfterTheyAreShown(t *testing.T) {
	h := &host{}
	keys := down + enter + down + down + enter + // update.claude: off
		down + enter + // usage.record turned over
		down + down + enter + // journal
		down + enter + back + back + back + back + "haiku" + enter + // model
		down + enter + // sandbox
		esc + esc + enter // Save
	p, last, all := run(t, h, "", keys)
	if p == nil || p.ID != "chg-1" || len(h.dropped) != 0 {
		t.Fatalf("%+v\n%s", p, last)
	}
	nothing, none := []byte(`""`), []byte("null")
	want := Edits{Changes: []Edit{{Key: "update.claude", Value: inJSON(`"off"`), Old: nothing}, {Key: "usage.record", Value: inJSON("false"), Old: nothing},
		{Folder: "journal", Path: "model", Value: []byte(`"haiku"`), Old: none}, {Folder: "journal", Path: "sandbox.enabled", Value: []byte("true"), Old: none}}}
	if len(h.asked) != 1 || !reflect.DeepEqual(h.asked[0], want) {
		t.Errorf("asked %+v", h.asked)
	}
	for _, s := range []string{"update.claude    auto → off", "Save             4 changes", "default · haiku · 2 changed", "  model                  opus → haiku"} {
		if !strings.Contains(all, s) {
			t.Errorf("no %q in what was shown\n%s", s, all)
		}
	}
	wantLast := `Save these changes?

  update.claude             auto → off    now
  usage.record              true → false  now
  journal  model            opus → haiku  in new sessions
  journal  sandbox.enabled  false → true  in new sessions

  Writes ~/a/.claude/settings.json.

❯ Save
  Back
  Discard them

↑↓ move · Enter choose · Esc back
`
	if last != wantLast {
		t.Errorf("\n%s\nwant\n%s", last, wantLast)
	}
}

func TestBackFromTheChangesAndDiscardingThem(t *testing.T) {
	h := &host{}
	// Esc goes back with the change kept; then discarded.
	p, _, all := run(t, h, "", down+down+enter+esc+esc+esc+down+down+enter)
	if p != nil || len(h.asked) != 2 || !reflect.DeepEqual(h.dropped, []string{"chg-1", "chg-1"}) {
		t.Errorf("%+v asked %d dropped %v\n%s", p, len(h.asked), h.dropped, all)
	}
	// Ctrl-C on the list of changes takes the proposal back too.
	h = &host{}
	if p, _, _ := run(t, h, "", down+down+enter+esc+"\x03"); p != nil || len(h.dropped) != 1 {
		t.Errorf("%+v %v", p, h.dropped)
	}
	// Cancel asks nothing, whatever was changed.
	h = &host{}
	if p, _, _ := run(t, h, "", down+down+enter+up+up+up+enter); p != nil || len(h.asked) != 0 {
		t.Errorf("%+v %v", p, h.asked)
	}
}

// A setting that needs no yes is listed by Esc without a proposal, so that nothing is to
// be taken back; the list's Save proposes it.
func TestEscListsWithoutProposingWhatNeedsNoYes(t *testing.T) {
	turned := down + down + enter + esc
	for keys, asked := range map[string]int{esc + "\x03": 0, down + down + enter: 0, down + enter + up + up + enter: 0, enter: 1} {
		h := &host{quiet: "usage.record"}
		if p, _, all := run(t, h, "", turned+keys); len(h.asked) != asked || len(h.dropped) != 0 || (p != nil) != (asked == 1) || !strings.Contains(all, "Save these changes?") {
			t.Errorf("%q: %+v, asked %d, dropped %v", keys, p, len(h.asked), h.dropped)
		}
	}
}

func TestAChangeTurnedBackIsNone(t *testing.T) {
	h := &host{}
	_, last, _ := run(t, h, "", down+down+enter+enter+esc)
	if len(h.asked) != 0 || !strings.Contains(last, "usage.record     true   (default)") {
		t.Errorf("%+v\n%s", h.asked, last)
	}
}

func TestARefusalIsShownAndTheChangesStay(t *testing.T) {
	h := &host{refuse: "backup.schedule was changed meanwhile and is 04:00 now; nothing was changed."}
	_, last, _ := run(t, h, "", down+down+enter+esc+"\x03")
	if h.looked != 1 || len(h.asked) != 0 || !strings.Contains(last, "is 04:00 now; nothing was changed.") || !strings.Contains(last, "true → false") {
		t.Errorf("%+v\n%s", h.asked, last)
	}
}

func TestTypingSearchesKeysDescriptionsAndHeadings(t *testing.T) {
	_, last, _ := run(t, &host{}, "", "BACK\x03")
	if !strings.Contains(last, "Settings of studio   BACK▏") || !strings.Contains(last, "❯ backup.schedule") || strings.Contains(last, "host_name") {
		t.Errorf("by heading and key:\n%s", last)
	}
	_, last, _ = run(t, &host{}, "", "daily\x03")
	if !strings.Contains(last, "❯ backup.schedule") {
		t.Errorf("by description:\n%s", last)
	}
	_, last, _ = run(t, &host{}, "", "journal\x03")
	if !strings.Contains(last, "❯ journal") || strings.Contains(last, "entry") {
		t.Errorf("a folder:\n%s", last)
	}
	_, last, _ = run(t, &host{}, "", "capacity\x03")
	if !strings.Contains(last, "❯ entry") || !strings.Contains(last, "  journal") {
		t.Errorf("what a folder has:\n%s", last)
	}
	// Nothing matches: Enter does not save; Esc takes the search back.
	h := &host{}
	_, last, _ = run(t, h, "", down+down+enter+"zz"+enter+"\x03")
	if !strings.Contains(last, "Nothing matches.") || len(h.asked) != 0 {
		t.Errorf("%s", last)
	}
	_, last, _ = run(t, &host{}, "", "zz"+esc+"\x03")
	if !strings.Contains(last, "❯ host_name") {
		t.Errorf("%s", last)
	}
	_, last, _ = run(t, &host{}, "", "bz"+back+"\x03")
	if !strings.Contains(last, "Settings of studio   b▏") {
		t.Errorf("%s", last)
	}
}

func TestAChoiceBeginsWithWhatCountsWithoutIt(t *testing.T) {
	_, last, _ := run(t, &host{}, "", down+enter+"\x03")
	want := `update.claude

❯ Use the default (auto)
  auto
  off

  The update mode.

↑↓ move · Enter choose · Esc back
`
	if last != want {
		t.Errorf("\n%s\nwant\n%s", last, want)
	}
	// Picking the default's own value writes it.
	h := &host{}
	run(t, h, "", down+enter+down+enter+esc+enter)
	if len(h.asked) != 1 || string(h.asked[0].Changes[0].Value) != string(inJSON(`"auto"`)) {
		t.Errorf("%+v", h.asked)
	}
}

func TestATypedValueIsCheckedAndEmptyTakesTheDefault(t *testing.T) {
	h := &host{}
	_, _, all := run(t, h, "journal", up+up+up+enter+"wrong"+enter+"\x03")
	if !strings.Contains(all, `"4wrong" does not fit.`) || strings.Contains(all, "capacity: \"4wrong") || !strings.Contains(all, "empty: use the host's default (8)") {
		t.Errorf("%s", all)
	}
	h = &host{}
	_, _, all = run(t, h, "journal", up+up+up+enter+back+enter+esc+enter)
	if len(h.asked) != 1 || !reflect.DeepEqual(h.asked[0].Changes, []Edit{{Key: "folder.capacity", Folder: "journal", Remove: true, Old: inJSON("4")}}) {
		t.Errorf("%+v", h.asked)
	}
	if !strings.Contains(all, "4 → 8") || !strings.Contains(all, "(host default)") {
		t.Errorf("%s", all)
	}
}

func TestWordsAreTickedAndTheSameAsTheDefaultIsNoValue(t *testing.T) {
	h := &host{}
	run(t, h, "journal", down+down+down+enter+" "+enter+esc+enter)
	if len(h.asked) != 1 || string(h.asked[0].Changes[0].Value) != string(inJSON(`["direct", "messages"]`)) {
		t.Errorf("%+v", h.asked)
	}
	h = &host{}
	run(t, h, "journal", down+down+down+enter+down+" "+enter+enter+down+" "+enter+esc)
	if len(h.asked) != 0 {
		t.Errorf("%+v", h.asked)
	}
	h = &host{}
	run(t, h, "journal", down+down+down+enter+down+" "+enter+esc+enter)
	if len(h.asked) != 1 || string(h.asked[0].Changes[0].Value) != string(inJSON("[]")) {
		t.Errorf("none ticked: %+v", h.asked)
	}
}

func TestATableIsShownWithTheCommandThatSetsIt(t *testing.T) {
	_, last, _ := run(t, &host{}, "", up+up+up+enter+"\x03")
	if !strings.Contains(last, "nestbox settings set rules.dispatch '<value>'") || !strings.Contains(last, "❯ Back") {
		t.Errorf("%s", last)
	}
	_, last, _ = run(t, &host{}, "journal", down+down+down+down+enter+"\x03")
	if !strings.Contains(last, "nestbox settings set folder.messaging.scope_pairs '<value>' --folder journal") {
		t.Errorf("%s", last)
	}
	_, last, _ = run(t, &host{}, "entry", down+down+down+down+enter+"\x03")
	if !strings.Contains(last, "nestbox settings set entry.messaging.scope_pairs '<value>'\n") {
		t.Errorf("%s", last)
	}
}

func TestAFolderOpenedAtOnceSavesFromItsOwnPage(t *testing.T) {
	h := &host{}
	p, _, all := run(t, h, "journal", down+down+enter+up+up+up+up+enter+enter)
	if p == nil || len(h.asked) != 1 || h.asked[0].Changes[0].Path != "sandbox.enabled" {
		t.Errorf("%+v %+v\n%s", p, h.asked, all)
	}
	if !strings.HasPrefix(strings.TrimLeft(all, "\r"), "Settings of journal\n\n❯ permission_mode") {
		t.Errorf("%s", all)
	}
}

func TestAListLookedAtIsNoChange(t *testing.T) {
	h := &host{}
	// Direct is added; then the list is looked at again, and then put back.
	run(t, h, "journal", down+down+down+enter+" "+enter+enter+enter+esc+"\x03")
	if len(h.asked) != 1 || string(h.asked[0].Changes[0].Value) != string(inJSON(`["direct", "messages"]`)) {
		t.Errorf("%+v", h.asked)
	}
	d := data()
	d.Folders[1].Settings[3].Own, d.Folders[1].Settings[3].Value, d.Folders[1].Settings[3].From = `["messages", "direct"]`, "messages, direct", ""
	h = &host{}
	runOn(t, h, d, "journal", down+down+down+enter+enter+esc)
	if len(h.asked) != 0 {
		t.Errorf("a list in another order: %+v", h.asked)
	}
}

func TestAFolderFollowsAHostDefaultChangedInTheSameMenu(t *testing.T) {
	toDefault := "defaults.sub" + enter + " " + down + " " + enter + esc // direct in place of messages
	h, d := &host{}, data()
	d.Settings = append(d.Settings, Setting{Key: "defaults.subscribe", Group: "Messages", Form: "words", Choices: []string{"direct", "messages", "events"}, Own: `["messages"]`, Value: "messages", UnderFrom: "default", About: "What folders take in."})
	// journal keeps messages: the ticks are those of the host default as it was.
	_, _, all := runOn(t, h, d, "", toDefault+"journal"+enter+down+down+down+enter+" "+down+" "+enter+esc+esc+esc+"\x03")
	if !strings.Contains(all, "subscribe              direct   (host default)") {
		t.Errorf("the page does not follow the default:\n%s", all)
	}
	if !strings.Contains(all, "journal  subscribe  messages (host default) → messages  now") {
		t.Errorf("the list does not say what changes:\n%s", all)
	}
	if len(h.asked) != 1 || len(h.asked[0].Changes) != 2 || string(h.asked[0].Changes[1].Value) != string(inJSON(`["messages"]`)) {
		t.Errorf("%+v", h.asked)
	}
}

func TestASpaceBelongsToTheSearch(t *testing.T) {
	h := &host{}
	_, last, _ := run(t, h, "", "keep read\x03")
	if !strings.Contains(last, "keep read▏") || !strings.Contains(last, "❯ usage.record  true") {
		t.Errorf("%s", last)
	}
}

// A switch whose two values have words of their own turns over between these; turned
// back it is no change.
func TestASwitchOfTwoWordsTurnsOver(t *testing.T) {
	d := data()
	d.Settings = append([]Setting{{Key: "plugin.by_hand", Form: "switch", Choices: []string{"off", "on"}, Value: "off", From: "default", Under: "off", UnderFrom: "default"}}, d.Settings...)
	h := &host{}
	p, _, all := runOn(t, h, d, "", enter+esc+enter)
	if p == nil || len(h.asked) != 1 || !reflect.DeepEqual(h.asked[0].Changes, []Edit{{Key: "plugin.by_hand", Value: inJSON(`"on"`), Old: []byte(`""`)}}) || !strings.Contains(all, "off → on") {
		t.Errorf("%+v %+v\n%s", p, h.asked, all)
	}
	h = &host{}
	if p, _, _ := runOn(t, h, d, "", enter+enter+esc); p != nil || len(h.asked) != 0 {
		t.Errorf("turned back: %+v", h.asked)
	}
	d.Settings[0].Own, d.Settings[0].Value, d.Settings[0].From = `"on"`, "on", ""
	if _, _, _ = runOn(t, h, d, "", enter+esc+enter); len(h.asked) != 1 || string(h.asked[0].Changes[0].Value) != string(inJSON(`"off"`)) {
		t.Errorf("turned off: %+v", h.asked)
	}
}
