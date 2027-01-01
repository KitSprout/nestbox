package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/changes"
	"nestbox/internal/changes/stored"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/coretest"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/switchlog"
)

// storedChange is a change as the version before stored it.
type storedChange struct {
	id, kind, lock, content, details, old, new, state string
	revertOf                                          string
	target                                            string // "" is the host
}

func (c storedChange) insert() string {
	q := func(s string) string { return sqlQuote(s) }
	if c.target == "" {
		c.target = "the host"
	}
	return `INSERT INTO changes (id, kind, target, lock, content, description, description_hash, source, asked_by, needs_confirm, state,
		created_at, old_value, new_value, details, statement, revert_of) VALUES (` + strings.Join([]string{q(c.id), q(c.kind), q(c.target), q(c.lock), q(c.content),
		q("Change " + c.id + "\nTarget: the host\nChange: as asked\n"), q(confirm.Hash("Change " + c.id + "\nTarget: the host\nChange: as asked\n")), q("terminal"), q("terminal (pid 1)"), "1", q(c.state), "1798387299000", q(c.old),
		q(c.new), q(c.details), q("As asked?"), q(c.revertOf)}, ", ") + `)`
}

// setting is a change of one setting as a command asks for it.
type setting struct {
	Key    string `json:"key"`
	Folder string `json:"folder,omitempty"`
	Value  string `json:"value"`
}

// asked sends a request of a terminal to a warden that runs in the test, and
// gives its answer.
func asked(t *testing.T, w *core.Warden, op string, args any) api.Response {
	t.Helper()
	req, err := api.NewRequest(op, "", args)
	if err != nil {
		t.Fatal(err)
	}
	req.TTY = true
	var got *api.Response
	w.Request(coretest.Terminal(), req, func(r api.Response) { got = &r })
	w.RunPending()
	if got == nil {
		t.Fatalf("%s: no answer", op)
	}
	return *got
}

// recordOf is a change as the warden shows it.
func recordOf(t *testing.T, w *core.Warden, id string) change.RecordReply {
	t.Helper()
	var rec change.RecordReply
	if err := json.Unmarshal(asked(t, w, coredecl.OpShow, change.IDArgs{ID: id}).Data, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// confirmChange confirms a change at a terminal; it has to be applied then.
func confirmChange(t *testing.T, w *core.Warden, id string) {
	t.Helper()
	if r := asked(t, w, coredecl.OpConfirm, change.ConfirmArgs{ID: id}); !r.OK {
		t.Fatalf("%s: %+v", id, r.Error)
	}
	if rec := recordOf(t, w, id); rec.State != "applied" {
		t.Fatalf("%s is %s: %s", id, rec.State, rec.Reason)
	}
}

// soonAfter is a time at which nothing of the releases' data is too old to be kept.
var soonAfter = time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)

const (
	flagsLine  = `extra_flags = ["--verbose"]`
	timeLine   = `schedule = "+3:30"`
	hostInData = "config/host.toml"
)

// editHost replaces parts of host.toml in the data of a release, as its user did
// by hand.
func editHost(t *testing.T, lay layout.Layout, oldnew ...string) string {
	t.Helper()
	b, err := os.ReadFile(lay.HostSettings())
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer(oldnew...).Replace(string(b))
	putFile(t, lay.HostSettings(), text)
	return text
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// What waited in the version before for its yes, with a key that this version
// names or writes in another way, applies what it said then. The hand edit is
// one after which nestbox wrote the file itself: it is known by its keys and not
// by its text. All of them wait on one host, but for the hand edit, whose host has
// another file; each is confirmed on a host of its own that is like that one.
//
//gate:slow its cases each run a host on the converted data of a release
func TestAWaitingChangeOfAKeyWithAnotherNameAppliesWhatItSaid(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		change storedChange
		edit   []string // of host.toml by hand
		want   []string // the parts of host.toml that differ from the converted one, old and new
	}{
		"a setting": {change: storedChange{kind: changes.KindSetting, lock: "setting:host.toml::entry.extra_flags",
			content: `{"key":"entry.extra_flags","value":"[\"--debug\"]"}`, details: "{}", old: `["--verbose"]`, new: `["--debug"]`},
			want: []string{`["--verbose"]`, `["--debug"]`}},
		"a setting that is taken out": {change: storedChange{kind: changes.KindSetting, lock: "setting:host.toml::entry.extra_flags",
			content: `{"key":"entry.extra_flags","value":"","unset":true}`, details: "{}", old: `["--verbose"]`, new: `[]`},
			want: []string{"service." + flagsLine + "\n", ""}},
		"a setting of the entry named as a folder": {change: storedChange{kind: changes.KindSetting, lock: "setting:host.toml::entry.extra_flags",
			content: `{"key":"folder.extra_flags","value":"[\"--debug\"]","folder":"entry"}`, details: "{}", old: `["--verbose"]`, new: `["--debug"]`},
			want: []string{`["--verbose"]`, `["--debug"]`}},
		"several settings": {change: storedChange{kind: changes.KindMany, lock: "settings",
			content: `{"keys":[{"key":"entry.extra_flags","value":"[\"--debug\"]","old":"[\"--verbose\"]"},{"key":"backup.schedule","value":"\"+4:30\"","old":"\"+3:30\""}]}`,
			details: `{"keys":[{"path":"entry.extra_flags","name":"entry.extra_flags","old":"[\"--verbose\"]","new":"[\"--debug\"]"},{"path":"backup.schedule","name":"backup.schedule","old":"\"+3:30\"","new":"\"+4:30\""}],` +
				`"rows":[{"key":"backup.schedule","old":"+3:30","new":"+4:30","when":"now"},{"folder":"entry","key":"entry.extra_flags","old":"[--verbose]","new":"[--debug]","when":"restarts entry when idle"}]}`},
			want: []string{`["--verbose"]`, `["--debug"]`, "03:30", "04:30"}},
		"a hand edit": {change: storedChange{kind: changes.KindDirectEdit, lock: "direct_edit:host.toml",
			content: jsonText(t, map[string]string{"file": "host.toml", "content": "schema = 1\n[entry]\nextra_flags = [\"--debug\"]\n", "hash": "0011223344556677"}),
			details: `{"changes":["host.toml: backup.schedule: \"+3:30\" -> \"03:30\"","host.toml: entry.extra_flags: [\"--verbose\"] -> [\"--debug\"]","host.toml: entry.permission_mode: (absent) -> \"plan\""],` +
				`"keys":[{"path":"backup.schedule","name":"backup.schedule","old":"\"+3:30\"","new":"\"03:30\""},{"path":"entry.extra_flags","name":"entry.extra_flags","old":"[\"--verbose\"]","new":"[\"--debug\"]"},` +
				`{"path":"entry.permission_mode","name":"entry.permission_mode","old":"","new":"\"plan\""}],"list":{}}`},
			edit: []string{timeLine, `schedule = "03:30"`, flagsLine, `extra_flags = ["--debug"] # mine` + "\npermission_mode = \"plan\""},
			want: []string{`["--verbose"]`, `["--debug"] # mine` + "\npermission_mode = \"plan\""}},
	}
	id := func(name string) string { return "chg-" + strings.ReplaceAll(name, " ", "-") }
	hosts, stored := map[bool]saved{}, map[bool][]string{}
	const count = `SELECT count(*) FROM changes`
	for _, edited := range []bool{false, true} {
		lay := releaseLocation(t, "0.4.1")
		for name, c := range cases {
			if (c.edit != nil) == edited {
				c.change.id, c.change.state = id(name), "pending"
				execRaw(t, lay, c.change.insert())
				editHost(t, lay, c.edit...)
			}
		}
		stored[edited] = queryAll(t, openRaw(t, lay.DB()), count)
		convertData(t, newSwitching(lay))
		hosts[edited] = saveLocation(t, lay)
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay, mine := hosts[c.edit != nil].copy(t), id(name)
			copied := filesOf(t, lay)["state/confirmed/host.toml"]
			w := startCoreAt(t, lay, soonAfter)
			w.RunPending()
			for id, state := range map[string]string{mine: "pending", "chg-9CYD": "pending"} {
				if rec := recordOf(t, w, id); rec.State != state {
					t.Errorf("after the start %s is %s: %s", id, rec.State, rec.Reason)
				}
			}
			if n, was := queryAll(t, openRaw(t, lay.DB()), count), stored[c.edit != nil]; !slices.Equal(n, was) {
				t.Errorf("%s changes after the start, %s before the conversion: one was proposed anew or lost", n, was)
			}
			confirmChange(t, w, mine)
			want := strings.NewReplacer(c.want...).Replace(copied)
			files := filesOf(t, lay)
			if files[hostInData] != want || files["state/confirmed/host.toml"] != want {
				t.Errorf("host.toml is\n%s\nits copy\n%s\nwant\n%s", files[hostInData], files["state/confirmed/host.toml"], want)
			}
		})
	}
}

// A change that the version before applied to such a key can be undone, and what
// was undone and done again since. All were recorded on one host; each is undone on a
// host of its own that is like that one.
//
//gate:slow its cases each run a host on the converted data of a release
func TestAPastChangeOfAKeyWithAnotherNameCanBeReverted(t *testing.T) {
	t.Parallel()
	edited := storedChange{id: "chg-EDIT", kind: changes.KindDirectEdit, lock: "direct_edit:host.toml", state: "applied",
		content: `{"file":"host.toml","content":"schema = 1\n[entry]\nextra_flags = [\"--verbose\"]\n","hash":"x"}`,
		details: `{"changes":["host.toml: entry.extra_flags: [\"--first\"] -> [\"--verbose\"]"],"keys":[{"path":"entry.extra_flags","name":"entry.extra_flags","old":"[\"--first\"]","new":"[\"--verbose\"]"}],"list":{}}`,
		old:     `["--first"]`, new: `["--verbose"]`}
	undone := storedChange{id: "chg-BACK", kind: changes.KindDirectEdit, lock: "direct_edit_revert:chg-X", state: "applied",
		content: `{"file":"host.toml","content":"","hash":"","revert":{"keys":[{"path":"entry.extra_flags","name":"entry.extra_flags","old":"[\"--verbose\"]","new":"[\"--first\"]"}],"list":{}}}`,
		details: edited.details, old: edited.old, new: edited.new}
	// Somebody had named the key as it is now, too early: the edit took it from
	// one name to the other.
	early := storedChange{id: "chg-EARL", kind: changes.KindDirectEdit, lock: "direct_edit:host.toml", state: "applied",
		content: `{"file":"host.toml","content":"schema = 1\n[entry]\nextra_flags = [\"--verbose\"]\n","hash":"x"}`,
		details: `{"changes":["",""],"keys":[{"path":"entry.extra_flags","name":"entry.extra_flags","old":"","new":"[\"--verbose\"]"},{"path":"entry.service.extra_flags","old":"[\"--first\"]","new":""}],"list":{}}`}
	many := storedChange{id: "chg-MANY", kind: changes.KindMany, lock: "settings", state: "applied",
		content: `{"keys":[{"key":"entry.extra_flags","value":"[\"--verbose\"]","old":"[\"--first\"]"}]}`,
		details: `{"keys":[{"path":"entry.extra_flags","name":"entry.extra_flags","old":"[\"--first\"]","new":"[\"--verbose\"]"}],"rows":[{"folder":"entry","key":"entry.extra_flags","old":"[--first]","new":"[--verbose]","when":"now"}]}`,
		old:     edited.old, new: edited.new}
	const first = `service.extra_flags = ["--first"]`
	lay := releaseLocation(t, "0.4.1")
	released := queryAll(t, openRaw(t, lay.DB()), `SELECT id FROM changes WHERE lock = 'setting:host.toml::entry.extra_flags'`)[0]
	host := convertedWith(t, edited.insert(), undone.insert(), early.insert(), many.insert())
	for name, c := range map[string]struct {
		stored storedChange
		id     string // of a change in the data; "" for that of stored
		want   string // the line of the start options after the revert
	}{
		"a setting":           {id: released, want: "service.extra_flags = []"},
		"a hand edit":         {stored: edited, want: first},
		"a revert":            {stored: undone, want: first},
		"an edit of the name": {stored: early, want: first},
		"several settings":    {stored: many, want: first},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := host.copy(t)
			if c.id == "" {
				c.id = c.stored.id
			}
			const named = `SELECT id FROM changes WHERE lock = '[{"file":"host.toml","key":"entry.service.extra_flags"}]'`
			if c.id == released && !slices.Contains(queryAll(t, openRaw(t, lay.DB()), named), released) {
				t.Error("what it writes does not have the name of now")
			}
			before := filesOf(t, lay)[hostInData]
			w := startCoreAt(t, lay, soonAfter)
			r := asked(t, w, coredecl.OpRevert, change.IDArgs{ID: c.id})
			var p change.Proposed
			if !r.OK || json.Unmarshal(r.Data, &p) != nil {
				t.Fatalf("%+v", r.Error)
			}
			if !strings.Contains(p.Statement, "entry.service.extra_flags") {
				t.Errorf("the revert says %q", p.Statement)
			}
			confirmChange(t, w, p.ID)
			if got, want := filesOf(t, lay)[hostInData], strings.Replace(before, "service."+flagsLine, c.want, 1); got != want {
				t.Errorf("host.toml is\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// Somebody had written the name of now beside the one of then, where it had no
// effect. An edit of it alone, undone after the conversion, leaves the value that
// was in force all the while, which has that name now; the rest is undone, and where
// there is no rest the undoing is refused. The cases
// that begin with the same file were recorded on one host.
//
//gate:slow it converts the data of a release for each of the files
func TestUndoingAnEditOfANameThatHadNoEffectLeavesTheValueInForce(t *testing.T) {
	t.Parallel()
	const (
		mode     = `{"path":"entry.permission_mode","name":"entry.permission_mode","old":"","new":"\"plan\""}`
		modeBack = `{"path":"entry.permission_mode","name":"entry.permission_mode","old":"\"plan\"","new":""}`
		later    = `"[\"--later\"]"`
		added    = `{"path":"entry.service.extra_flags","old":"","new":` + later + `}`
		gone     = `{"path":"entry.service.extra_flags","old":` + later + `,"new":""}`
		inWay    = `{"path":"entry.service","old":"","new":"\"mine\""}`
		planLine = "\npermission_mode = \"plan\""
	)
	edit := func(keys string) storedChange {
		return storedChange{kind: changes.KindDirectEdit, lock: "direct_edit:host.toml", state: "applied",
			content: `{"file":"host.toml","content":"schema = 1\n","hash":"x"}`, details: `{"changes":[],"keys":[` + keys + `],"list":{}}`}
	}
	revert := func(keys, details string) storedChange {
		return storedChange{kind: changes.KindDirectEdit, lock: "direct_edit_revert:chg-X", state: "pending", revertOf: "chg-X",
			content: `{"file":"host.toml","content":"","hash":"","revert":{"keys":[` + keys + `],"list":{}}}`, details: `{"changes":[],"keys":[` + details + `],"list":{}}`}
	}
	type file struct {
		line string // beside the start options in force, in the file and its copy
		mode bool   // the edit set the start mode too
	}
	cases := map[string]struct {
		change storedChange
		file
	}{
		"a revert that waits":                    {revert(mode+","+added, modeBack+","+gone), file{"\nservice.extra_flags = [\"--later\"]", true}},
		"a revert that waits, of its removal":    {revert(mode+","+gone, modeBack+","+added), file{"", true}},
		"a revert that waits, of one in the way": {revert(mode+","+inWay, modeBack), file{"\nservice = \"mine\"", true}},
		"an edit":                                {edit(mode + "," + added), file{"\nservice.extra_flags = [\"--later\"]", true}},
		"an edit of nothing else":                {edit(added), file{"\nservice.extra_flags = [\"--later\"]", false}},
		"a revert of nothing else":               {func() storedChange { r := revert(gone, added); r.state = "applied"; return r }(), file{"\nservice.extra_flags = [\"--later\"]", false}},
	}
	id := func(name string) string { return "chg-" + strings.NewReplacer(" ", "-", ",", "").Replace(name) }
	locations := map[file]layout.Layout{}
	for name, c := range cases {
		lay, ok := locations[c.file]
		if !ok {
			lay = releaseLocation(t, "0.4.1")
			locations[c.file] = lay
			lines := flagsLine + c.line
			if c.mode {
				lines += planLine
			}
			putFile(t, filepath.Join(lay.Confirmed(), "host.toml"), editHost(t, lay, flagsLine, lines))
		}
		c.change.id = id(name)
		execRaw(t, lay, c.change.insert())
	}
	hosts, journals := map[file]saved{}, map[file]*switchlog.Journal{}
	for f, lay := range locations {
		journals[f] = convertData(t, newSwitching(lay))
		hosts[f] = saveLocation(t, lay)
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay, j := hosts[c.file].copy(t), journals[c.file]
			before := filesOf(t, lay)[hostInData]
			if !strings.Contains(before, "\nservice."+flagsLine) {
				t.Fatalf("converted to\n%s", before)
			}
			w := startCoreAt(t, lay, soonAfter)
			mine := id(name)
			id := mine
			if c.change.state == "applied" {
				r := asked(t, w, coredecl.OpRevert, change.IDArgs{ID: id})
				var p change.Proposed
				switch {
				case !c.mode: // it changed nothing else, so nothing is left to undo
					if r.OK || r.Error.Code != "not_revertible" || !strings.Contains(r.Error.Message, "changed nothing, so there is nothing to undo") {
						t.Fatalf("the revert of an edit without effect: %+v", r)
					}
				case !r.OK || json.Unmarshal(r.Data, &p) != nil:
					t.Fatalf("%+v", r.Error)
				case strings.Contains(p.Statement, "extra_flags"):
					t.Errorf("the revert says %q", p.Statement)
				}
				id = p.ID
			}
			if id != "" {
				confirmChange(t, w, id)
			}
			if got, want := filesOf(t, lay)[hostInData], strings.Replace(before, planLine, "", 1); got != want {
				t.Errorf("host.toml is\n%s\nwant\n%s", got, want)
			}
			recorded, err := switchlog.ReadRecord(lay, j.ID)
			i := slices.IndexFunc(recorded, func(l switchlog.Line) bool { return l.What == "changes.content" && l.Entry == mine })
			if err != nil || i < 0 || recorded[i].Tell || !strings.Contains(recorded[i].Text, "entry.extra_flags") || strings.Contains(recorded[i].Text, "--") {
				t.Errorf("recorded %+v %v", recorded, err)
			}
		})
	}
}

// Whatever else holds a key's name or value: each column as it is stored
// afterwards. What needs no other name or form is the same, byte for byte.
func TestTheKeysInEveryStoredChangeAreNamedAsNow(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	stored := []storedChange{
		{id: "a", kind: changes.KindSetting, lock: "setting:host.toml::backup.schedule", content: `{"key":"backup.schedule","value":"+4:15"}`, old: `"+3:30"`, new: `"+4:15"`},
		{id: "b", kind: changes.KindSetting, lock: "setting:folders.toml:web:service.extra_flags", content: `{"value":"[ \"--a\" ]","key":"folder.service.extra_flags","folder":"web"}`, old: `[]`, new: `["--a"]`},
		{id: "c", kind: changes.KindSetting, lock: "setting:host.toml::entry.extra_flags", content: `{"key":"entry.extra_flags","value":"","now":true}`, old: `["--a"]`, new: `[]`},
		{id: "d", kind: changes.KindClaudeSetting, lock: "claude:/x", content: `{"target":"user","key_path":"entry.extra_flags","op":"set","value":"+3:30"}`, details: `{"key":["entry","extra_flags"]}`},
		{id: "e", kind: changes.KindSetting, lock: "x", content: `no longer JSON entry.extra_flags`, old: "+3:30"},
		{id: "f", kind: changes.KindMany, lock: "settings", content: `{"keys":[{"key":"folder.extra_flags","folder":"entry","old":"","set":"[]"}],"claude":[{"folder":"entry","key_path":"entry.extra_flags","value":1}]}`,
			details: `{"keys":[],"claude":[{"folder":"entry","record":{"file":"/x","key":["entry","extra_flags"],"before":{"present":false},"written":{"present":true,"value":1}}}],` +
				`"rows":[{"folder":"entry","key":"entry.extra_flags","old":"-","new":"1","when":"now"},{"key":"backup.schedule","old":"+3:30 (changed since; it was set to 03:00)","new":"+4:30 (default)","when":"now"}]}`},
		{id: "g", kind: changes.KindDirectEdit, lock: "direct_edit:host.toml", content: `{"file":"host.toml","content":"update = [","hash":"x"}`,
			details: `{"changes":["host.toml: entry.extra_flags: (absent) -> []"],"keys":[{"path":"entry.extra_flags","name":"entry.extra_flags","old":"","new":"[]"}],"list":{}}`, new: "[]"},
		{id: "i", kind: changes.KindMany, lock: "settings", content: `{"keys":[{"key":"backup.schedule","value":"+4:30","old":"\"+3:30\""}]}`,
			details: `{"keys":[{"path":"backup.schedule","name":"backup.schedule","old":"\"+3:30\"","new":"\"+4:30\""}],"rows":[{"key":"backup.schedule","old":"+3:30","new":"+4:30","when":"now"}]}`,
			old:     `"+3:30"`, new: `"+4:30"`},
		{id: "j", kind: changes.KindMany, lock: "settings", content: `{"keys":[{"key":"backup.schedule","value":"\"+3:30\"","set":"\"+4:30\""}]}`,
			details: `{"keys":[{"path":"backup.schedule","name":"backup.schedule","old":"\"05:00\"","new":"\"+3:30\""}],"rows":[{"key":"backup.schedule","old":"05:00 (changed since; it was set to 04:30)","new":"+3:30","when":"now"}]}`,
			old:     `"05:00"`, new: `"+3:30"`},
		{id: "k", kind: changes.KindDirectEdit, lock: "direct_edit:host.toml", content: `{"file":"host.toml","content":"","hash":""}`,
			details: `{"changes":["host.toml: backup.schedule: \"+3:30\" -\u003e \"+4:30\""],"keys":[{"path":"backup.schedule","name":"backup.schedule","old":"\"+3:30\"","new":"\"+4:30\""}],"list":{}}`,
			old:     `"+3:30"`, new: `"+4:30"`},
		{id: "l", kind: changes.KindDirectEdit, lock: "direct_edit:host.toml", content: `{"file":"host.toml","content":"","hash":""}`,
			details: `{"changes":["",""],"keys":[{"path":"entry.extra_flags","name":"entry.extra_flags","old":"[\"--a\"]","new":"[\"--b\"]"},{"path":"entry.service.extra_flags","old":"[\"--c\"]","new":"[\"--d\"]"}],"list":{}}`},
		{id: "m", kind: changes.KindClaudeSetting, lock: "claude:/x", content: `{"target":"shared","folder":"web","key_path":"env","op":"add","value":[1]}`, details: `{"key":["env"]}`},
		{id: "n", kind: changes.KindClaudeSetting, lock: "claude:/x", content: `{"target":"entry","key_path":"env","op":"drop","value":"a"}`, details: `{"key":["env"]}`},
		{id: "o", kind: changes.KindClaudeSetting, lock: "claude:/x", content: `{"target":"entry","key_path":"env","op":"remove"}`, details: `{"key":["env"]}`},
		{id: "p", kind: changes.KindSetting, lock: "setting:host.toml::usage.interval", content: `{"key":"usage.interval","value":"20m","unset":true}`},
		{id: "h", kind: "folder_add", lock: "folder-add:/entry.extra_flags", content: `{"path":"/entry.extra_flags"}`},
	}
	var add []string
	for _, c := range stored {
		if c.state = "applied"; c.details == "" {
			c.details = "{}"
		}
		add = append(add, c.insert())
	}
	add = append(add, `INSERT INTO waits VALUES ('entry', 'apply', 'changes', 'applied', 'apply', '{"change":"c","previous":{"entry.extra_flags":"[\"--a\"]","entry.capacity":""}}', 1),
			('docs', 'apply', 'changes', 'applied', 'apply', '{"change":"","previous":null}', 2), ('entry', 'restart', 'online', 'x', 'y', '{"previous":{"entry.extra_flags":""}}', 3)`,
		`INSERT INTO changes_applies VALUES ('entry', 'c', '{"entry.extra_flags":"[]"}', '2026-12-27T16:00:00Z', 1), ('web', 'b', '{"folder.service.extra_flags":"[]"}', '2026-12-27T16:00:00Z', 0)`)
	execRaw(t, lay, add...)
	j := convertData(t, newSwitching(lay))
	db := openRaw(t, lay.DB())
	flags := func(s string) string { return strings.ReplaceAll(s, "entry.extra_flags", "entry.service.extra_flags") }
	want := map[string]storedChange{}
	for _, c := range stored {
		want[c.id] = c
	}
	change := func(id string, by func(*storedChange)) {
		c := want[id]
		by(&c)
		want[id] = c
	}
	change("a", func(c *storedChange) {
		c.lock, c.content, c.old, c.new = `[{"file":"host.toml","key":"backup.schedule"}]`, `{"key":"backup.schedule","value":"04:15"}`, `"03:30"`, `"04:15"`
	})
	change("b", func(c *storedChange) {
		c.lock, c.content = `[{"file":"folders.toml","folder":"web","key":"service.extra_flags"}]`, `{"key":"folder.service.extra_flags","folder":"web","value":"[ \"--a\" ]"}`
	})
	change("c", func(c *storedChange) {
		c.lock, c.content = `[{"file":"host.toml","key":"entry.service.extra_flags"}]`, `{"key":"entry.service.extra_flags","remove":true,"now":true}`
	})
	change("d", func(c *storedChange) {
		c.lock, c.content = `[{"file":"/x","key":"entry.extra_flags"}]`, `{"target":"user","key_path":"entry.extra_flags","value":"+3:30"}`
	})
	change("e", func(c *storedChange) { c.lock = `[{"file":"x"}]` })
	for id, content := range map[string]string{"m": `{"target":"shared","folder":"web","key_path":"env","add":[[1]]}`, "n": `{"target":"entry","key_path":"env","drop":"a"}`,
		"o": `{"target":"entry","key_path":"env","remove":true}`} {
		change(id, func(c *storedChange) {
			// One item is what the change is about, not the list.
			item := map[string]string{"m": `,"item":"[1]"`, "n": `,"item":"\"a\""`}[id]
			c.lock, c.content = `[{"file":"/x","key":"env"`+item+`}]`, content
		})
	}
	change("p", func(c *storedChange) {
		c.lock, c.content = `[{"file":"host.toml","key":"usage.interval"}]`, `{"key":"usage.interval","remove":true}`
	})
	change("h", func(c *storedChange) { c.lock = `[{"file":"folders.toml","key":"/entry.extra_flags"}]` })
	change("f", func(c *storedChange) {
		c.lock = `[{"file":"/x","key":"entry.extra_flags"}]`
		c.content = `{"changes":[{"key":"folder.service.extra_flags","folder":"entry","remove":true,"old":"","set":"[]"},{"target":"entry","key_path":"entry.extra_flags","value":1,"old":null}]}`
		c.details = strings.NewReplacer("+3:30", "03:30", "+4:30", "04:30").Replace(c.details)
	})
	change("g", func(c *storedChange) { c.details = strings.ReplaceAll(flags(c.details), ">", `\u003e`) })
	change("i", func(c *storedChange) {
		c.content = `{"changes":[{"key":"backup.schedule","value":"+4:30","old":"\"+3:30\""}]}`
	})
	change("j", func(c *storedChange) {
		c.content = `{"changes":[{"key":"backup.schedule","value":"\"+3:30\"","set":"\"+4:30\""}]}`
	})
	for id, lock := range map[string]string{"i": `[{"file":"host.toml","key":"backup.schedule"}]`, "j": `[{"file":"host.toml","key":"backup.schedule"}]`,
		"g": `[{"file":"host.toml"}]`, "k": `[{"file":"host.toml"}]`, "l": `[{"file":"host.toml"}]`} {
		change(id, func(c *storedChange) { c.lock = lock })
	}
	for _, id := range []string{"i", "j", "k"} {
		change(id, func(c *storedChange) {
			for _, s := range []*string{&c.content, &c.details, &c.old, &c.new} {
				*s = strings.NewReplacer("+3:30", "03:30", "+4:30", "04:30").Replace(*s)
			}
		})
	}
	change("l", func(c *storedChange) { // of the two values that each had, those of the former name were in force
		c.details = `{"changes":["host.toml: entry.service.extra_flags: [\"--a\"] -\u003e [\"--b\"]"],` +
			`"keys":[{"path":"entry.service.extra_flags","name":"entry.service.extra_flags","old":"[\"--a\"]","new":"[\"--b\"]"}],"list":{}}`
	})
	for id, c := range want {
		if c.details == "" {
			c.details = "{}"
		}
		got := queryAll(t, db, `SELECT lock || '|' || content || '|' || details || '|' || old_value || '|' || new_value || '|' || statement FROM changes WHERE id = ?`, id)[0]
		if w := strings.Join([]string{c.lock, c.content, c.details, c.old, c.new, "As asked?"}, "|"); got != w {
			t.Errorf("%s\n got  %s\n want %s", id, got, w)
		}
	}
	for q, want := range map[string][]string{
		`SELECT service_name || ' ' || data FROM waits WHERE service_name IN ('entry', 'docs') ORDER BY since`: {
			`entry {"change":"c","previous":{"entry.capacity":"","entry.service.extra_flags":"[\"--a\"]"}}`, `docs {"change":"","previous":null}`, `entry {"previous":{"entry.extra_flags":""}}`},
		`SELECT folder || ' ' || previous FROM changes_applies ORDER BY folder`: {`entry {"entry.service.extra_flags":"[]"}`, `web {"folder.service.extra_flags":"[]"}`},
	} {
		if got := queryAll(t, db, q); !slices.Equal(got, want) {
			t.Errorf("%s\n got  %q\n want %q", q, got, want)
		}
	}
	lines, err := switchlog.ReadRecord(lay, j.ID)
	if err != nil || !slices.ContainsFunc(lines, func(l switchlog.Line) bool { return l.What == "changes.content" && l.Entry == "g" && !l.Tell }) {
		t.Errorf("the edit whose text does not read is not recorded: %v %+v", err, lines)
	}
}

// A file with such a key under both names: the one in force stays, in the file
// and in its copy, and the user is told once.
func TestAKeyUnderBothNamesIsToldWithTheResultOfTheSwitch(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	const text = "schema = 1\n[entry]\nservice.extra_flags = [\"--b\"]\nextra_flags = [\"--a\"] # now\n"
	putFile(t, lay.HostSettings(), text)
	putFile(t, filepath.Join(lay.Confirmed(), "host.toml"), text)
	j := convertData(t, newSwitching(lay))
	files := filesOf(t, lay)
	const want = "schema = 2\n[entry]\n# service.extra_flags = [\"--b\"]\nservice.extra_flags = [\"--a\"] # now\n"
	if files[hostInData] != want || files["state/confirmed/host.toml"] != want || files["state/confirmed/host.toml.form-1"] != text {
		t.Errorf("%q", files)
	}
	lines, _ := switchlog.ReadRecord(lay, j.ID)
	told := switchlog.Told(lines)
	if len(told) != 1 || told[0].What != hostInData || told[0].Entry != "entry.service.extra_flags" || !strings.Contains(told[0].Text, `["--b"], which had no effect`) {
		t.Errorf("told %+v", told)
	}
}

// A conversion of files that was cut after some of them goes on from there, and
// keeps the copy of the former form.
func TestAConversionThatFindsSomeFilesConvertedLeavesThemAndTheirFormerCopies(t *testing.T) {
	t.Parallel()
	once, _ := convertedRelease(t)
	cut := releaseLocation(t, "0.4.1")
	want := filesOf(t, once)
	// The copy of host.toml was converted, the file not yet.
	for _, p := range []string{"state/confirmed/host.toml", "state/confirmed/host.toml.form-1"} {
		putFile(t, filepath.Join(cut.Data, filepath.FromSlash(p)), want[p])
	}
	convertData(t, newSwitching(cut))
	got := filesOf(t, cut)
	for _, p := range []string{hostInData, "config/folders.toml", "config/rules.toml", "state/confirmed/host.toml", "state/confirmed/host.toml.form-1", "state/confirmed/folders.toml"} {
		if got[p] != want[p] {
			t.Errorf("%s is\n%s\nwant\n%s", p, got[p], want[p])
		}
	}
}

// A settings file that is a link stays one: what it points to is converted, and
// put back.
func TestASettingsFileThatIsALinkIsConvertedWhereItPointsTo(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	real := filepath.Join(t.TempDir(), "dotfiles", "host.toml")
	was := editHost(t, lay)
	putFile(t, real, was)
	if err := os.Remove(lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		b, _ := os.ReadFile(real)
		if to, err := os.Readlink(lay.HostSettings()); err != nil || to != real {
			t.Errorf("no link any more: %v", err)
		}
		return string(b)
	}
	j := convertData(t, newSwitching(lay))
	if got := read(); got != inFormTwo(t, "host.toml", was) {
		t.Errorf("converted to\n%s", got)
	}
	if err := switchlog.PutBack(lay, j.Set); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != was {
		t.Errorf("put back as\n%s", got)
	}
}

// The entry's start options count under their new name wherever a key is looked
// for by its name: one that they use cannot be ruled out.
func TestAnOptionOfTheEntryCannotBeRuledOutWhileItIsUsed(t *testing.T) {
	t.Parallel()
	lay, _ := convertedRelease(t)
	w := startCoreAt(t, lay, soonAfter)
	r := asked(t, w, changes.KindSetting, setting{Key: "blacklist.flags", Value: `["--verbose"]`})
	quiet(t, w)
	if r.OK || !strings.Contains(r.Error.Message, "entry: ") || !strings.Contains(r.Error.Message, "web: ") {
		t.Errorf("%+v", r)
	}
}

// Who names a key as the version before did is told its name of now.
func TestAFormerNameOfAKeyIsAnsweredWithTheOneItHas(t *testing.T) {
	t.Parallel()
	w := startCoreAt(t, layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}, soonAfter)
	const now = "entry.extra_flags is no longer a setting; its name is entry.service.extra_flags now."
	content := func(v any) json.RawMessage { return json.RawMessage(jsonText(t, v)) }
	for name, c := range map[string]struct {
		op   string
		args any
		says string
	}{
		"set":                  {changes.KindSetting, setting{Key: "entry.extra_flags", Value: "[]"}, now},
		"set, as a folder's":   {changes.KindSetting, setting{Key: "folder.extra_flags", Folder: core.EntryFolder, Value: "[]"}, now},
		"several":              {changes.KindMany, stored.Many{Changes: []stored.Part{{Key: "entry.extra_flags", Value: json.RawMessage(`"[]"`)}}}, now},
		"a proposal":           {coredecl.OpPropose, change.ProposeArgs{Kind: changes.KindSetting, Content: content(map[string]string{"key": "entry.extra_flags", "value": "[]"})}, now},
		"a name of no version": {changes.KindSetting, setting{Key: "entry.flags", Value: "[]"}, "nestbox has no setting entry.flags; run 'nestbox settings keys' to list settings."},
		"a folder's own":       {changes.KindSetting, setting{Key: "folder.extra_flags", Folder: "web", Value: "[]"}, "nestbox has no setting folder.extra_flags; run 'nestbox settings keys' to list settings."},
	} {
		if r := asked(t, w, c.op, c.args); r.OK || r.Error.Exit != api.ExitUsage || r.Error.Message != c.says {
			t.Errorf("%s: %+v", name, r.Error)
		}
	}
	quiet(t, w) // what its start writes is there before the folder goes
}

// Settings that somebody wrote before the first install for the version before
// have the names of now after the first start.
func TestAFormerNameInSettingsWrittenByHandIsConvertedAtTheFirstStart(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	putFile(t, lay.HostSettings(), "schema = 1\n# mine\n[entry]\nextra_flags = [\"--verbose\"] # why\n[backup]\nschedule = \"+3:30\"\n")
	startCoreAt(t, lay, soonAfter)
	const want = "schema = 2\n# mine\n[entry]\nservice.extra_flags = [\"--verbose\"] # why\n[backup]\nschedule = \"03:30\"\n"
	if files := filesOf(t, lay); files[hostInData] != want || files["state/confirmed/host.toml"] != want {
		t.Errorf("host.toml is\n%s\nits copy\n%s", files[hostInData], files["state/confirmed/host.toml"])
	}
}

// What of such a file could not be kept as it was is in the log, once and without
// the values, which can hold a secret.
func TestWhatTheFirstStartCouldNotKeepOfAFileWrittenByHandIsLogged(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	putFile(t, lay.HostSettings(), "schema = 1\n[entry]\nservice.extra_flags = [\"--later\"]\nextra_flags = [\"--verbose\"]\n")
	sink := &logtest.Sink{}
	for range 2 {
		log := logx.New(sink, clock.Real(), nil, "warden")
		w, err := core.New(core.Options{Layout: lay, Version: "0.5.0", Reader: readerVersion, Host: "box", Clock: clocktest.New(soonAfter), Log: log,
			Settings: loadSettings(lay, log, &settingsfile.UnknownKeys{})}, offlineModules()...)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Start(ctx); err != nil {
			t.Fatal(err)
		}
		quiet(t, w)
		w.Close()
	}
	got := sink.Find("", "settings.load", "setting_not_kept", "")
	if len(got) != 1 {
		t.Fatalf("logged %+v", got)
	}
	if text := got[0].Attr("what"); got[0].Level != logx.Warn || got[0].Attr("file") != "host.toml" || got[0].Attr("key") != "entry.service.extra_flags" ||
		!strings.HasPrefix(text, "entry.service.extra_flags, which had no effect, is taken out") || !strings.Contains(text, "entry.extra_flags was set to") {
		t.Errorf("logged %+v", got[0])
	}
	if all := fmt.Sprintf("%+v", sink.Records()); strings.Contains(all, "--later") || strings.Contains(all, "--verbose") {
		t.Errorf("a value is in the log: %s", all)
	}
}

// The keys of this version go by the names that the conversion gives them: none is
// a name of before, and the one that was renamed is there.
func TestNoKeyHasANameThatTheConversionTakesAway(t *testing.T) {
	t.Parallel()
	var names []string
	for _, d := range programDecls() {
		for _, k := range d.Keys() {
			names = append(names, k.Name())
			if now := settings.NowNamed(k.Name(), 1); now != k.Name() {
				t.Errorf("%s would become %s", k.Name(), now)
			}
		}
	}
	if now := settings.NowNamed("entry.extra_flags", 1); !slices.Contains(names, now) {
		t.Errorf("there is no key %s", now)
	}
}
