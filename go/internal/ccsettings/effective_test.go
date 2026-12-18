package ccsettings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// levels builds the contents of a set of files, highest level first; an empty
// text is a file that does not exist.
func levels(files ...[2]string) []Content {
	var out []Content
	for _, f := range files {
		scope := map[string]Scope{"managed": Managed, "service": Service, "local": Local, "shared": Shared, "user": User}[f[0]]
		c := Content{File: File{Scope: scope, Path: "/" + f[0] + ".json"}}
		if f[1] != "" {
			c.Exists, c.Data = true, []byte(f[1])
			if !strings.HasPrefix(f[1], "{") && !strings.HasPrefix(f[1], "[") {
				c.ParseErr = ErrNotJSON
			}
		}
		out = append(out, c)
	}
	return out
}

func TestAValueComesFromTheHighestLevelThatSetsIt(t *testing.T) {
	e := Combine(levels(
		[2]string{"local", `{"model":"opus","sandbox":{"enabled":true}}`},
		[2]string{"shared", `{"model":"haiku","sandbox":{"enabled":false,"autoAllowBashIfSandboxed":true}}`},
		[2]string{"user", `{"model":"sonnet","theme":"dark"}`},
	), nil, "")
	for path, want := range map[string]struct{ value, file string }{
		"model":                            {`"opus"`, "/local.json"},
		"sandbox.enabled":                  {`true`, "/local.json"},
		"sandbox.autoAllowBashIfSandboxed": {`true`, "/shared.json"},
		"theme":                            {`"dark"`, "/user.json"},
	} {
		s, ok := e.Setting(path)
		if !ok || string(s.Value) != want.value || s.File.Path != want.file {
			t.Errorf("%s: %+v (%v), want %s from %s", path, s, ok, want.value, want.file)
		}
	}
	if _, ok := e.Setting("nothing"); ok {
		t.Error("a key no level sets is absent")
	}
}

func TestRulesOfEveryLevelAreListedDenyAskAllowEachWithItsFile(t *testing.T) {
	e := Combine(levels(
		[2]string{"shared", `{"permissions":{"deny":["Bash(rm *)"],"allow":["Read"]}}`},
		[2]string{"user", `{"permissions":{"allow":["Read","Edit"],"ask":["Bash(git push *)"],"deny":["WebFetch"]}}`},
	), nil, "")
	var deny, allow []string
	for _, r := range e.Rules.Deny {
		deny = append(deny, r.Text+"@"+r.File.Path)
	}
	for _, r := range e.Rules.Allow {
		allow = append(allow, r.Text+"@"+r.File.Path)
	}
	if strings.Join(deny, ",") != "Bash(rm *)@/shared.json,WebFetch@/user.json" {
		t.Errorf("deny %v", deny)
	}
	if strings.Join(allow, ",") != "Read@/shared.json,Edit@/user.json" {
		t.Errorf("allow %v (an item both levels give is listed once, with the higher file)", allow)
	}
	if len(e.Rules.Ask) != 1 || e.Rules.Ask[0].File.Path != "/user.json" {
		t.Errorf("ask %+v", e.Rules.Ask)
	}
}

func TestOtherListsCombineAndKeepEachItemsFile(t *testing.T) {
	e := Combine(levels(
		[2]string{"local", `{"permissions":{"additionalDirectories":["/a"]}}`},
		[2]string{"user", `{"permissions":{"additionalDirectories":["/b","/a"]}}`},
	), nil, "")
	l, ok := e.List("permissions.additionalDirectories")
	if !ok || len(l) != 2 || string(l[0].Value) != `"/a"` || l[0].File.Path != "/local.json" ||
		string(l[1].Value) != `"/b"` || l[1].File.Path != "/user.json" {
		t.Fatalf("list %+v", l)
	}
}

func TestTheStartModeIsTheModeANewSessionStartsIn(t *testing.T) {
	files := levels([2]string{"user", `{"permissions":{"defaultMode":"acceptEdits"}}`})
	e := Combine(files, nil, "plan")
	if e.Mode.Value != "plan" || e.Mode.Source != ModeFromStart {
		t.Fatalf("mode %+v", e.Mode)
	}
	e = Combine(files, nil, "")
	if e.Mode.Value != "acceptEdits" || e.Mode.Source != ModeFromSettings || e.Mode.File.Path != "/user.json" {
		t.Fatalf("mode %+v", e.Mode)
	}
	e = Combine(levels([2]string{"user", `{}`}), nil, "")
	if e.Mode.Value != "default" || e.Mode.Source != ModeFromClaudeCode {
		t.Fatalf("mode %+v", e.Mode)
	}
}

func TestAutoAndBypassFromAFolderFileAreShownWithoutEffect(t *testing.T) {
	e := Combine(levels(
		[2]string{"shared", `{"permissions":{"defaultMode":"auto"}}`},
		[2]string{"user", `{"permissions":{"defaultMode":"plan"}}`},
	), nil, "")
	if e.Mode.Value != "plan" || e.Mode.File.Path != "/user.json" {
		t.Fatalf("mode %+v", e.Mode)
	}
	if e.Mode.Ignored == nil || e.Mode.Ignored.Value != "auto" || e.Mode.Ignored.File.Path != "/shared.json" {
		t.Fatalf("the shared value is shown without effect: %+v", e.Mode.Ignored)
	}
	e = Combine(levels([2]string{"local", `{"permissions":{"defaultMode":"bypassPermissions"}}`}), nil, "")
	if e.Mode.Value != "default" || e.Mode.Ignored == nil {
		t.Fatalf("mode %+v", e.Mode)
	}
	e = Combine(levels([2]string{"user", `{"permissions":{"defaultMode":"auto"}}`}), nil, "")
	if e.Mode.Value != "auto" || e.Mode.Ignored != nil {
		t.Fatalf("auto from the user settings counts: %+v", e.Mode)
	}
}

func TestAFileThatDoesNotParseIsNamedAndLeftOut(t *testing.T) {
	e := Combine(levels(
		[2]string{"local", `not json`},
		[2]string{"user", `{"model":"sonnet"}`},
	), nil, "")
	if s, ok := e.Setting("model"); !ok || s.File.Path != "/user.json" {
		t.Fatalf("the rest still combines: %+v", s)
	}
	var bad []Level
	for _, l := range e.Levels {
		if l.State == LevelUnparsable {
			bad = append(bad, l)
		}
	}
	if len(bad) != 1 || bad[0].File.Path != "/local.json" || bad[0].Err == nil {
		t.Fatalf("levels %+v", e.Levels)
	}
}

func TestAnUnreadableManagedLevelIsUnknown(t *testing.T) {
	e := Combine(levels([2]string{"user", `{}`}), errors.New("permission denied"), "")
	if !e.ManagedUnknown() {
		t.Fatal("the managed level is unknown when its folder could not be listed")
	}
	managed := Content{File: File{Scope: Managed, Path: "/m.json"}, ReadErr: errors.New("permission denied")}
	e = Combine(append([]Content{managed}, levels([2]string{"user", `{}`})...), nil, "")
	if !e.ManagedUnknown() || e.Levels[0].State != LevelUnknown {
		t.Fatalf("levels %+v", e.Levels)
	}
	e = Combine(levels([2]string{"managed", ""}, [2]string{"user", `{}`}), nil, "")
	if e.ManagedUnknown() {
		t.Fatal("a managed file that is not there is known to be empty")
	}
}

func TestEffectiveIsReadFromTheFilesEachTime(t *testing.T) {
	loc, root := testLocator(t)
	folder := filepath.Join(root, "work")
	mkdir(t, folder)
	set, _ := loc.Files(folder)
	writeFile(t, set.User.Path, `{"model":"sonnet"}`)
	writeFile(t, set.Local.Path, `{"model":"opus"}`)
	if s, _ := ReadEffective(set, "").Setting("model"); string(s.Value) != `"opus"` {
		t.Fatalf("model %s", s.Value)
	}
	if err := os.WriteFile(set.Local.Path, []byte(`{"model":"haiku"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if s, _ := ReadEffective(set, "").Setting("model"); string(s.Value) != `"haiku"` {
		t.Fatalf("a hand edit shows at the next read: %s", s.Value)
	}
}

func TestTheBypassSwitchOffIsFoundWithItsFile(t *testing.T) {
	e := Combine(levels(
		[2]string{"shared", `{"permissions":{"disableBypassPermissionsMode":"disable"}}`},
	), nil, "")
	s, ok := e.Setting("permissions.disableBypassPermissionsMode")
	if !ok || string(s.Value) != `"disable"` || s.File.Path != "/shared.json" {
		t.Fatalf("setting %+v", s)
	}
}

func TestAValueIsUnknownOnlyWhenALevelAboveItsOwnCouldNotBeRead(t *testing.T) {
	files := levels(
		[2]string{"managed", ``},
		[2]string{"local", `{"model":"opus"}`},
		[2]string{"shared", ``},
		[2]string{"user", `{"theme":"dark"}`},
	)
	files[2].ReadErr = errors.New("permission denied") // the shared file
	e := Combine(files, nil, "")
	for scope, want := range map[Scope]bool{Managed: false, Service: false, Local: false, Shared: false, User: true, 0: true} {
		top, got := e.UnreadAbove(scope)
		if got != want || (got && top != Shared) {
			t.Errorf("above %v: %v %v, want %v", scope, top, got, want)
		}
	}
	// A managed folder that cannot be listed may override every level,
	// managed-settings.json included.
	e = Combine(levels([2]string{"local", `{"model":"opus"}`}), errors.New("permission denied"), "")
	for _, scope := range []Scope{Managed, Local, User, 0} {
		if top, ok := e.UnreadAbove(scope); !ok || top != Managed {
			t.Errorf("above %v with the managed folder unreadable: known", scope)
		}
	}
	if _, ok := Combine(levels([2]string{"user", `{}`}), nil, "").UnreadAbove(0); ok {
		t.Error("every level was read and a value no level sets is unknown")
	}
}
