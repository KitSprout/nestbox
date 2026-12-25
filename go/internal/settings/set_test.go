package settings_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

const hostTOML = `schema = 1
# this host
host_name = "studio"

[update]
claude = "off"
check_interval = "12h"

[defaults]
capacity = 8

[entry]
capacity = 4

[messaging]
rate_per_minute = "off"

[usage]
session_reads_per_hour = 12

[login]
remind_days = [5, 1]
`

const foldersTOML = `schema = 1

[[folder]]
short = "work"
path = "/home/u/work"
capacity = 16
expires = { at = "2027-01-01T00:00:00+08:00", action = "disable" }

  [folder.service]
  extra_flags = ["--verbose"]

[[folder]]
short = "notes"
path = "/home/u/notes"
state = "disabled"
`

const rulesTOML = `schema = 1

[default_handler]
untargeted = "work"

[[dispatch]]
from = "host"
label = "data"
to = "notes"
`

func files(host, folders, rules string) map[settings.File][]byte {
	m := map[settings.File][]byte{}
	if host != "" {
		m[settings.HostFile] = []byte(host)
	}
	if folders != "" {
		m[settings.FoldersFile] = []byte(folders)
	}
	if rules != "" {
		m[settings.RulesFile] = []byte(rules)
	}
	return m
}

func parse(t *testing.T, raw map[settings.File][]byte) *settings.Set {
	t.Helper()
	s, rep := registry(t).Parse(raw)
	if len(rep.Problems) != 0 || s == nil {
		t.Fatalf("problems: %v", rep.Problems)
	}
	return s
}

func TestAbsentKeysAndAbsentFilesTakeTheirDefaults(t *testing.T) {
	for name, raw := range map[string]map[settings.File][]byte{
		"no files":     files("", "", ""),
		"schema only":  files("schema = 1\n", "schema = 1\n", "schema = 1\n"),
		"empty tables": files("schema = 1\n[update]\n[limits]\n", "schema = 1\n", "schema = 1\n[default_handler]\n"),
	} {
		s := parse(t, raw)
		if updateClaude.Get(s) != "auto" || checkInterval.Get(s) != 24*time.Hour ||
			restartAfter.Get(s) != 180*time.Second || logRetention.Get(s) != settings.On(720*time.Hour) ||
			ratePerMinute.Get(s) != settings.On(60) || readsPerHour.Get(s) != settings.Off[int]() ||
			defaultsCapacity.Get(s).Set || entryCapacity.Get(s).Set || !protectFiles.Get(s) ||
			!reflect.DeepEqual(remindDays.Get(s), []int{7, 3, 1}) || hostName.Get(s) != "box" ||
			untargeted.Get(s) != "" || dispatch.Get(s) != nil || maxCost.Get(s) != 1.0 {
			t.Errorf("%s: a default was not used", name)
		}
		if len(s.Folders()) != 0 {
			t.Errorf("%s: folders %v", name, s.Folders())
		}
	}
}

func TestValuesInTheFilesAreRead(t *testing.T) {
	s := parse(t, files(hostTOML, foldersTOML, rulesTOML))
	if updateClaude.Get(s) != "off" || checkInterval.Get(s) != 12*time.Hour || hostName.Get(s) != "studio" ||
		ratePerMinute.Get(s) != settings.Off[int]() || readsPerHour.Get(s) != settings.On(12) ||
		!reflect.DeepEqual(remindDays.Get(s), []int{5, 1}) {
		t.Error("host values not read")
	}
	if untargeted.Get(s) != "work" ||
		!reflect.DeepEqual(dispatch.Get(s), []dispatchRule{{From: "host", Label: "data", To: "notes"}}) {
		t.Errorf("rules values not read: %v", dispatch.Get(s))
	}
	if got := s.Folders(); !reflect.DeepEqual(got, []string{"work", "notes"}) {
		t.Errorf("folders %v", got)
	}
	if !s.HasFolder("notes") || s.HasFolder("entry") {
		t.Error("HasFolder")
	}
	if folderPath.For(s, "work") != "/home/u/work" || folderState.For(s, "notes") != "disabled" ||
		folderState.For(s, "work") != "enabled" {
		t.Error("folder values not read")
	}
	if got := extraFlags.For(s, "work"); !reflect.DeepEqual(got, []string{"--verbose"}) {
		t.Errorf("sub-table value %v", got)
	}
	if got := folderExpires.For(s, "work"); !got.Set || got.V != (expiry{At: "2027-01-01T00:00:00+08:00", Action: "disable"}) {
		t.Errorf("inline table value %+v", got)
	}
	if folderExpires.For(s, "notes").Set {
		t.Error("an absent table read as set")
	}
	if string(s.Raw(settings.HostFile)) != hostTOML {
		t.Error("the raw file is not kept byte for byte")
	}
}

func TestFolderValuesFallBackToTheHostDefaults(t *testing.T) {
	s := parse(t, files(hostTOML, foldersTOML, ""))
	if got := folderCapacity.For(s, "work"); got != (settings.Opt[int]{V: 16, Set: true}) {
		t.Errorf("own value %+v", got)
	}
	if got := folderCapacity.For(s, "notes"); got != (settings.Opt[int]{V: 8, Set: true}) {
		t.Errorf("host default %+v", got)
	}
	if got := folderCapacity.For(s, "unlisted"); got != (settings.Opt[int]{V: 8, Set: true}) {
		t.Errorf("unlisted folder %+v", got)
	}
	if got := entryCapacity.Get(s); got != (settings.Opt[int]{V: 4, Set: true}) {
		t.Errorf("entry %+v", got)
	}
	s = parse(t, files("schema = 1\n", foldersTOML, ""))
	if folderCapacity.For(s, "notes").Set || entryCapacity.Get(s).Set {
		t.Error("an unset host default became set")
	}
	if folderState.Get(s) != "enabled" || updateClaude.For(s, "work") != "auto" {
		t.Error("Get of a folder key and For of a host key")
	}
}

func TestUnknownKeysAreIgnoredAndTheRestApplies(t *testing.T) {
	host := hostTOML + "\n[future]\nthing = 3\n"
	host = strings.Replace(host, "[update]\n", "[update]\nmystery = true\n", 1)
	folders := strings.Replace(foldersTOML, "capacity = 16\n", "capacity = 16\ncolour = \"blue\"\n", 1)
	rules := rulesTOML + "\n[[trigger]]\nat = \"09:00\"\n"
	s, rep := registry(t).Parse(files(host, folders, rules))
	if s == nil || len(rep.Problems) != 0 {
		t.Fatalf("an unknown key made the files invalid: %v", rep.Problems)
	}
	var got []string
	for _, u := range rep.Unknown {
		got = append(got, u.String())
	}
	want := []string{"host.toml: future.thing", "host.toml: update.mystery",
		"folders.toml: folder work: colour", "rules.toml: trigger"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("unknown keys %q, want %q", got, want)
	}
	if updateClaude.Get(s) != "off" || folderCapacity.For(s, "work").V != 16 || untargeted.Get(s) != "work" {
		t.Error("the rest of the files did not apply")
	}
}

func problems(t *testing.T, raw map[settings.File][]byte) []string {
	t.Helper()
	s, rep := registry(t).Parse(raw)
	if (s == nil) != (len(rep.Problems) > 0) {
		t.Errorf("a set came back with problems, or none without: %v", rep.Problems)
	}
	var out []string
	for _, p := range rep.Problems {
		out = append(out, p.File.Name()+" "+p.Key)
	}
	return out
}

func TestMalformedFilesAreRefusedWithTheFileAndKey(t *testing.T) {
	cases := []struct {
		name string
		raw  map[settings.File][]byte
		want string
	}{
		{"not TOML", files("schema = 1\nupdate = [\n", "", ""), "host.toml "},
		{"wrong type", files("schema = 1\n[update]\nclaude = 3\n", "", ""), "host.toml update.claude"},
		{"not a choice", files("schema = 1\n[update]\nclaude = \"never\"\n", "", ""), "host.toml update.claude"},
		{"below the floor", files("schema = 1\n[usage]\ninterval = \"1m\"\n", "", ""), "host.toml usage.interval"},
		{"bad duration", files("schema = 1\n[update]\ncheck_interval = \"daily\"\n", "", ""),
			"host.toml update.check_interval"},
		{"bad item", files("schema = 1\n[login]\nremind_days = [1, \"x\"]\n", "", ""), "host.toml login.remind_days"},
		{"a table where a value belongs", files("schema = 1\n[update.claude]\nx = 1\n", "", ""),
			"host.toml update.claude"},
		{"folder value", files("", "schema = 1\n[[folder]]\nshort = \"a\"\npath = \"/a\"\nstate = \"paused\"\n", ""),
			"folders.toml folder.a.state"},
		{"required key missing", files("", "schema = 1\n[[folder]]\nshort = \"a\"\n", ""), "folders.toml folder.a.path"},
		{"rules value", files("", "", "schema = 1\n[[dispatch]]\nfrom = 3\n"), "rules.toml dispatch"},
		{"folder not a table", files("", "schema = 1\nfolder = 3\n", ""), "folders.toml folder"},
		{"schema not a number", files("schema = \"one\"\n", "", ""), "host.toml schema"},
		{"schema zero", files("", "", "schema = 0\n"), "rules.toml schema"},
	}
	for _, c := range cases {
		got := problems(t, c.raw)
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: problems %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAFileWrittenForANewerVersionIsNotRead(t *testing.T) {
	s, rep := registry(t).Parse(files("schema = 2\n", "schema = 1\n", ""))
	if s != nil || len(rep.Problems) != 1 || !rep.Problems[0].Newer || rep.Problems[0].File != settings.HostFile {
		t.Fatalf("problems %+v", rep.Problems)
	}
	if !strings.Contains(rep.Problems[0].String(), "newer") {
		t.Errorf("the reason does not say why: %s", rep.Problems[0])
	}
}

func TestAValueOfTheConfirmedFilesThatCannotBeUsedIsLeftOutAndTheRestApplies(t *testing.T) {
	r := registry(t)
	left := func(rep settings.Report) []string {
		var out []string
		for _, p := range rep.Left {
			out = append(out, p.File.Name()+" "+p.Key)
		}
		return out
	}
	inForce := files("schema = 1\nhost_name = \"studio\"\n[update]\nclaude = \"never\"\n",
		"schema = 1\n[[folder]]\nshort = \"a\"\npath = \"/a\"\nstate = \"paused\"\ncapacity = 4\n", "")
	s, rep := r.ParseOver(inForce, inForce)
	if s == nil {
		t.Fatalf("problems %v", rep.Problems)
	}
	if got := left(rep); !reflect.DeepEqual(got, []string{"host.toml update.claude", "folders.toml folder.a.state"}) {
		t.Errorf("left out %q", got)
	}
	if !s.HasFolder("a") || folderPath.For(s, "a") != "/a" || hostName.Get(s) != "studio" {
		t.Error("the rest does not apply")
	}
	if s, _ := r.Parse(inForce); s != nil {
		t.Error("Parse took files with a value it refuses")
	}

	// A change beside such a value is taken, one that brings another is not.
	next := files(strings.Replace(string(inForce[settings.HostFile]), "studio", "desk", 1), string(inForce[settings.FoldersFile]), "")
	if s, rep := r.ParseOver(inForce, next); s == nil || hostName.Get(s) != "desk" {
		t.Errorf("a change beside it: %v", rep.Problems)
	}
	next = files("schema = 1\n[update]\nclaude = \"never\"\ncheck_interval = \"daily\"\n", "", "")
	if s, rep := r.ParseOver(inForce, next); s != nil || len(rep.Problems) != 1 || rep.Problems[0].Key != "update.check_interval" {
		t.Errorf("a new value that cannot be used: %v", rep.Problems)
	}

	// What is not a value of an optional key is refused as before.
	for name, inForce := range map[string]map[settings.File][]byte{
		"a folder without a usable path": files("", "schema = 1\n[[folder]]\nshort = \"a\"\npath = 3\n", ""),
		"a folder without a short name":  files("", "schema = 1\n[[folder]]\npath = \"/a\"\n", ""),
		"a file for a newer version":     files("schema = 2\n", foldersTOML, ""),
		"a file that is not TOML":        files("schema = 1\nupdate = [\n", foldersTOML, ""),
	} {
		if s, rep := r.ParseOver(inForce, inForce); s != nil || len(rep.Problems) == 0 {
			t.Errorf("%s: taken", name)
		}
	}
}

// A value that is left out is in the file all the same: a change of it is
// seen, with the confirmation its key asks for, and another value that cannot
// be used either is not taken for it.
func TestAChangeOfAValueThatIsLeftOutIsSeen(t *testing.T) {
	r := registry(t)
	inForce := files("schema = 1\n[defaults]\ncapacity = \"many\"\n", "", "")
	old, _ := r.ParseOver(inForce, inForce)
	for name, text := range map[string]string{"taken out": "schema = 1\n", "put right": "schema = 1\n[defaults]\ncapacity = 4\n"} {
		now, rep := r.ParseOver(inForce, files(text, "", ""))
		if now == nil {
			t.Fatalf("%s: %v", name, rep.Problems)
		}
		if d := r.Diff(old, now); len(d) != 1 || !settings.NeedsConfirmation(d) {
			t.Errorf("%s: %v", name, d)
		}
	}
	if s, _ := r.ParseOver(inForce, files("schema = 1\n[defaults]\ncapacity = \"more\"\n", "", "")); s != nil {
		t.Error("another value with the same fault was taken")
	}
}

func TestRegisteredChecksRunOverTheWholeSet(t *testing.T) {
	r := registry(t)
	r.Check(func(s *settings.Set) []settings.Problem {
		var out []settings.Problem
		seen := map[string]bool{}
		for _, short := range s.Folders() {
			p := folderPath.For(s, short)
			if seen[p] {
				out = append(out, settings.Problem{File: settings.FoldersFile, Key: "folder." + short + ".path",
					Reason: "the path is listed twice"})
			}
			seen[p] = true
		}
		return out
	})
	ok := files("", foldersTOML, "")
	if s, rep := r.Parse(ok); s == nil {
		t.Fatalf("problems %v", rep.Problems)
	}
	twice := files("", foldersTOML+"\n[[folder]]\nshort = \"w2\"\npath = \"/home/u/work\"\n", "")
	if s, rep := r.Parse(twice); s != nil || len(rep.Problems) != 1 || rep.Problems[0].Key != "folder.w2.path" {
		t.Errorf("problems %v", rep.Problems)
	}
	// The checks see only sets whose keys are valid one by one.
	if s, rep := r.Parse(files("schema = 1\n[update]\nclaude = 3\n", string(twice[settings.FoldersFile]), "")); s != nil ||
		len(rep.Problems) != 1 || rep.Problems[0].Key != "update.claude" {
		t.Errorf("problems %v", rep.Problems)
	}
}

func TestNewFilesStartWithTheirFormatVersion(t *testing.T) {
	for _, f := range []settings.File{settings.HostFile, settings.FoldersFile, settings.RulesFile} {
		text := string(settings.NewFile(f))
		if !strings.HasPrefix(text, "schema = 1\n") {
			t.Errorf("%s starts %q", f.Name(), text)
		}
		if s, rep := registry(t).Parse(map[settings.File][]byte{f: []byte(text)}); s == nil || len(rep.Unknown) != 0 {
			t.Errorf("%s does not parse cleanly: %v %v", f.Name(), rep.Problems, rep.Unknown)
		}
	}
	if settings.HostFile.Name() != "host.toml" || settings.FoldersFile.Name() != "folders.toml" ||
		settings.RulesFile.Name() != "rules.toml" {
		t.Error("file names")
	}
}

// A value tells the scope of the file part it comes from: the folder's own
// entry, the entry's table, the host's keys (a host default included),
// or none when it is the default.
func TestAValueNamesTheScopeItIsWrittenAt(t *testing.T) {
	s := parse(t, files(hostTOML, foldersTOML, ""))
	for _, c := range []struct {
		name string
		key  interface {
			WrittenAt(*settings.Set, string) (decl.Scope, bool)
		}
		short string
		want  decl.Scope
		ok    bool
	}{
		{"own folder value", folderCapacity, "work", decl.Folder, true},
		{"host default under a folder", folderCapacity, "notes", decl.Host, true},
		{"the entry's own", entryCapacity, "", decl.Entry, true},
		{"a host key", updateClaude, "", decl.Host, true},
		{"a folder list", extraFlags, "work", decl.Folder, true},
		{"a default", protectFiles, "", 0, false},
		{"a folder key at its default", permissionMode, "notes", 0, false},
	} {
		got, ok := c.key.WrittenAt(s, c.short)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %v %v, want %v %v", c.name, got, ok, c.want, c.ok)
		}
	}
	s = parse(t, files("schema = 1\n", foldersTOML, ""))
	if _, ok := folderCapacity.WrittenAt(s, "notes"); ok {
		t.Error("no file writes the capacity of notes")
	}
}
