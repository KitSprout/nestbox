package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/fsx"
	"nestbox/internal/switchlog"
)

// The whole way from the last release of form 1: the warden hands the switch
// on, the data is saved and converted while every service runs on, all services
// restart once together, and nothing that was stored, said by a hook or sent
// meanwhile is lost.
func TestAHostGoesToAVersionThatConvertsItsDataInOneOutage(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web", "docs", "off")
	lay := o.p.layout(o.home)
	ci := addCI(t, o, extdir.Interface)
	said := o.confirmAtTerminal("disable", "off", "--now")
	if !eventually(func() bool { _, on := o.running()["off"]; return !on }) {
		t.Fatalf("the folder turned off still runs: %s\n%s", said, o.logLines(`"off"`, "core.wait", "core.change"))
	}
	o.folders = []string{"web", "docs"}
	o.look()
	hookAs(t, o.session, o.pids["web"], "SessionStart", "s-web")
	hookAs(t, o.session, o.pids["docs"], "SessionStart", "s-docs")
	send := func(from, to, text string) string {
		t.Helper()
		out, isErr := toolText(t, ask(t, o.session, o.pids[from], fmt.Sprintf("send-%d", dropSeq.Add(1)),
			call(1, "inbox_send", map[string]any{"to": to, "text": text}))[1])
		if id := reMsg.FindString(out); id != "" && !isErr {
			return id
		}
		t.Fatalf("send to %s: %s", to, out)
		return ""
	}
	waiting := send("web", "docs", "look at the logs")
	if err := os.WriteFile(ci.away, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	item := send("web", "extension:ci", "main")
	if !within(commandTime, func() bool { return strings.Contains(o.command("inbox").stdout, "retry ") }) {
		t.Fatalf("no retry in the list:\n%s", o.command("inbox").stdout)
	}

	// A rule of the user's on a tool that has another name in the new version.
	rules := lay.UserSettings()
	user := map[string]any{}
	if b, err := os.ReadFile(rules); err == nil {
		if err := json.Unmarshal(b, &user); err != nil {
			t.Fatal(err)
		}
	}
	const former = "mcp__plugin_nestbox_nestbox__usage"
	user["permissions"] = map[string]any{"deny": []string{former}}
	b, _ := json.Marshal(user)
	if err := errors.Join(os.MkdirAll(filepath.Dir(rules), 0o700), os.WriteFile(rules, b, 0o600)); err != nil {
		t.Fatal(err)
	}

	before := map[string]map[string]string{"web": o.sessionStates("web"), "docs": o.sessionStates("docs")}

	// The first step waits for the extensions' lock before it reads anything.
	unlock, err := fsx.LockWithin(context.Background(), realClock, lay.ExtensionsLock(), patience)
	if err != nil {
		t.Fatal(err)
	}
	o.steerSwitch("convert/in the database hold")
	j := o.prepare(nil)
	o.handOver()
	o.waitLocked()
	o.sameServices("while the data is saved")
	o.plantFormOne()
	if r := o.command("status"); r.code != 4 || !strings.Contains(r.stderr, "nestbox is updating to "+newVersion+" (backup)") {
		t.Errorf("status meanwhile: %s", r)
	}
	if r := o.command("version"); r.code != 0 || !strings.HasPrefix(r.stdout, "nestbox "+oldVersion+" (switching to "+newVersion+": copying the stored data)\n") || !strings.Contains(r.stdout, "nestbox did not answer") {
		t.Errorf("version meanwhile: %s", r)
	}
	// A session that begins now is told by its hook, whose signal waits.
	hookAs(t, o.session, o.pids["docs"], "SessionStart", "s-late")
	if len(o.spooled()) == 0 {
		t.Error("the hook's signal does not wait in the spool")
	}
	if text, isErr := toolText(t, ask(t, o.session, o.pids["web"], "meanwhile", call(1, "inbox_send", map[string]any{"to": "docs", "text": "lost?"}))[1]); !isErr ||
		!strings.Contains(text, "nestbox is updating to "+newVersion) {
		t.Errorf("a tool meanwhile: %q", text)
	}
	unlock()

	o.waitHeld()
	o.sameServices("while the data is converted")
	if s := o.journal().Stage; s != switchlog.StageConvert {
		t.Errorf("the stage is %s", s)
	}
	// What an extension sends now waits for the new version.
	posted := make(chan result, 1)
	go func() {
		posted <- o.command("api", "send", "--extension", "ci", "--reply-to", item, "--text", "from outside")
	}()
	if b, _ := os.ReadFile(rules); strings.Contains(string(b), former+"_show") {
		t.Error("the rule was written while the data can still go back")
	}
	o.steerSwitch("")
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.startedOnceOn(newVersion)

	// The keeper ends the switch without waiting for the warden, which tells of the rules
	// a moment later: until then the answer lacks the line.
	var after result
	if !within(10*time.Second, func() bool {
		after = o.command("version")
		return after.code == 0 && strings.HasPrefix(after.stdout, "nestbox "+newVersion+"\n") &&
			strings.Contains(strings.Join(strings.Fields(after.stdout), " "), "the deny rule "+former+"_show was added beside "+former)
	}) {
		t.Errorf("version after: %s", after)
	}
	if b, _ := os.ReadFile(rules); !strings.Contains(string(b), `"`+former+`"`) || !strings.Contains(string(b), `"`+former+`_show"`) {
		t.Errorf("the rules after:\n%s", b)
	}
	if b, _ := os.ReadFile(lay.HostSettings()); string(b) != hostSettings {
		t.Errorf("host.toml after:\n%s", b)
	}
	if r := <-posted; r.code != 0 || o.inboxState(reMsg.FindString(r.stdout)) != "unread" {
		t.Errorf("api send of meanwhile: %s", r)
	}
	if s := o.inboxState(waiting); s != "unclaimed" {
		t.Errorf("the message that waited is %s", s)
	}
	doc, _, _ := o.statusJSON()
	if f := folderStatus(doc, "off"); f == nil || f["state"] != "disabled" {
		t.Errorf("the folder turned off: %v", f)
	}
	// The sessions of before ended while no warden ran: their hooks' signals say so.
	for f, ids := range before {
		for id := range ids {
			o.waitState(f, id, "ended")
		}
	}
	if !within(commandTime, func() bool { return len(o.spooled()) == 0 }) {
		t.Errorf("the spool %q", o.spooled())
	}
	// The extension takes its message up again on the new version.
	if err := os.Remove(ci.away); err != nil {
		t.Fatal(err)
	}
	o.termAnswer = menuDown + "\r"
	if out, code := o.onTerminal("extensions", "set", "ci"); code != 0 {
		t.Fatalf("set: exit %d\n%s", code, out)
	}
	if !within(commandTime, func() bool { return o.inboxState(item) == "answered" }) {
		t.Errorf("the message to the extension is %s\n%s", o.inboxState(item), o.logLines("inbox.handover"))
	}
	if n := len(o.recordedEvents("nestbox_rolled_back")) + len(o.recordedEvents("state_restored")); n != 0 {
		t.Errorf("events of a switch that succeeded: %s", o.command("events", "--all"))
	}
	if sets, _ := filepath.Glob(o.data("state", "backups", "set-*")); len(sets) != 1 || filepath.Base(sets[0]) != j.Set {
		t.Errorf("the sets kept: %q", sets)
	}
	o.sys.down()
}

// ciExt is an extension that takes messages; while the file away is there it
// cannot reach the outside.
type ciExt struct{ dir, away string }

// addCI adds it for the interface, which the program of the version before serves.
func addCI(t *testing.T, o *older, number string) ciExt {
	t.Helper()
	c := ciExt{dir: filepath.Join(o.home, "ci"), away: filepath.Join(o.home, "away")}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"nestbox-extension.json": `{` + number + `, "name": "ci", "version": "1.0.0", "brief": "build and report",
			"messages": {"subscribe": [{"kind": "message", "run": ["./take.sh"]}]}}`,
		"take.sh": fmt.Sprintf("#!/bin/sh\n[ -e '%s' ] && { echo 'no network' >&2; exit 6; }\ncat > item.json\n", c.away),
	} {
		if err := os.WriteFile(filepath.Join(c.dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	o.termAnswer = "\r"
	defer func() { o.termAnswer = "" }()
	if out, code := o.onTerminal("extensions", "add", c.dir); code != 0 || !strings.Contains(out, "ci was added") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	return c
}

// writtenFor has its author write it for the interface.
func (c ciExt) writtenFor(t *testing.T, was, number string) {
	t.Helper()
	c.edit(t, `{`+was+`, `, `{`+number+`, `)
}

// needs has the extension ask for that nestbox or a newer one from now on.
func (c ciExt) needs(t *testing.T, nestbox string) {
	t.Helper()
	c.edit(t, `"brief"`, `"needs": {"nestbox": "`+nestbox+`"}, "brief"`)
}

// edit changes the first old of its manifest.
func (c ciExt) edit(t *testing.T, old, text string) {
	t.Helper()
	manifest := filepath.Join(c.dir, "nestbox-extension.json")
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	text = strings.Replace(string(b), old, text, 1)
	if err := os.WriteFile(manifest, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
