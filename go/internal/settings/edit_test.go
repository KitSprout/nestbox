package settings_test

import (
	"strings"
	"testing"

	"nestbox/internal/settings"
)

func edited(t *testing.T, got []byte, err error, want string) {
	t.Helper()
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestAHostValueIsChangedInPlace(t *testing.T) {
	src := "schema = 2\n# my host\nhost_name = \"a\"   # first part of addresses\n\n[update]\n# mode\nclaude = \"auto\"  # or off\ncheck_interval = \"24h\"\n\n[limits]\nlog_file_mb = 10\n"
	got, err := settings.SetText([]byte(src), settings.HostFile, "", "update.claude", `"off"`)
	edited(t, got, err, strings.Replace(src, `claude = "auto"`, `claude = "off"`, 1))

	got, err = settings.SetText([]byte(src), settings.HostFile, "", "host_name", `"b"`)
	edited(t, got, err, strings.Replace(src, `"a"`, `"b"`, 1))

	got, err = settings.SetText([]byte(src), settings.HostFile, "", "update.nestbox", `"off"`)
	edited(t, got, err, strings.Replace(src, "check_interval = \"24h\"\n", "check_interval = \"24h\"\nnestbox = \"off\"\n", 1))

	got, err = settings.SetText([]byte(src), settings.HostFile, "", "usage.record", `true`)
	edited(t, got, err, src+"\n[usage]\nrecord = true\n")

	got, err = settings.SetText([]byte(src), settings.HostFile, "", "defaults.messaging.scope", `"folder"`)
	edited(t, got, err, src+"\n[defaults.messaging]\nscope = \"folder\"\n")

	got, err = settings.SetText([]byte(src), settings.HostFile, "", "limits.log_file_mb", "")
	edited(t, got, err, strings.Replace(src, "log_file_mb = 10\n", "", 1))

	got, err = settings.SetText([]byte(src), settings.HostFile, "", "usage.record", "")
	edited(t, got, err, src)

	got, err = settings.SetText([]byte("schema = 2\n[update]\nclaude = \"auto\"\n"), settings.HostFile, "", "env_x", `1`)
	edited(t, got, err, "schema = 2\nenv_x = 1\n[update]\nclaude = \"auto\"\n")
}

func TestDottedAndNestedFormsAreFound(t *testing.T) {
	src := "schema = 2\nupdate.claude = \"auto\"\n\n[defaults]\nmessaging.scope = \"host\"\n"
	got, err := settings.SetText([]byte(src), settings.HostFile, "", "update.claude", `"off"`)
	edited(t, got, err, strings.Replace(src, `update.claude = "auto"`, `update.claude = "off"`, 1))
	got, err = settings.SetText([]byte(src), settings.HostFile, "", "defaults.messaging.scope", `"folder"`)
	edited(t, got, err, strings.Replace(src, `"host"`, `"folder"`, 1))
	got, err = settings.SetText([]byte(src), settings.HostFile, "", "defaults.capacity", `4`)
	edited(t, got, err, src+"capacity = 4\n")
	if _, err := settings.SetText([]byte(src), settings.HostFile, "", "defaults.messaging", `1`); err == nil {
		t.Error("a value over a table with keys of its own was written")
	}
	if _, err := settings.SetText([]byte(src), settings.HostFile, "", "update.claude", `"unterminated`); err == nil {
		t.Error("a value that is not TOML was written")
	}
	if _, err := settings.SetText([]byte("schema = [\n"), settings.HostFile, "", "a", `1`); err == nil {
		t.Error("a malformed file was edited")
	}
}

func TestARulesValueIsWrittenWithoutThePrefixOfItsName(t *testing.T) {
	src := "schema = 2\n\n[default_handler]\nuntargeted = \"\"   # empty: the entry\n"
	got, err := settings.SetText([]byte(src), settings.RulesFile, "", "default_handler.untargeted", `"work"`)
	edited(t, got, err, strings.Replace(src, `untargeted = ""`, `untargeted = "work"`, 1))
}

const editFolders = `schema = 2
# the list

# work things
[[folder]]
short = "work"   # never changes
path = "/w"
mystery = 7

  [folder.service]
  # careful
  extra_flags = ["--a"]

[[folder]]
short = "notes"
path = "/n"
service = { extra_flags = ["--b"] }

# a closing note
`

func TestAFolderValueIsChangedInItsOwnBlock(t *testing.T) {
	got, err := settings.SetText([]byte(editFolders), settings.FoldersFile, "work", "state", `"disabled"`)
	edited(t, got, err, strings.Replace(editFolders, "mystery = 7\n", "mystery = 7\nstate = \"disabled\"\n", 1))

	got, err = settings.SetText([]byte(editFolders), settings.FoldersFile, "work", "service.extra_flags", `["--c"]`)
	edited(t, got, err, strings.Replace(editFolders, `["--a"]`, `["--c"]`, 1))

	got, err = settings.SetText([]byte(editFolders), settings.FoldersFile, "notes", "state", `"disabled"`)
	edited(t, got, err, strings.Replace(editFolders, "service = { extra_flags = [\"--b\"] }\n",
		"service = { extra_flags = [\"--b\"] }\nstate = \"disabled\"\n", 1))

	got, err = settings.SetText([]byte(editFolders), settings.FoldersFile, "work", "backup.exclude", `true`)
	edited(t, got, err, strings.Replace(editFolders, "  extra_flags = [\"--a\"]\n",
		"  extra_flags = [\"--a\"]\n\n  [folder.backup]\n  exclude = true\n", 1))

	got, err = settings.SetText([]byte(editFolders), settings.FoldersFile, "work", "service.extra_flags", "")
	edited(t, got, err, strings.Replace(editFolders, "  extra_flags = [\"--a\"]\n", "", 1))

	if _, err := settings.SetText([]byte(editFolders), settings.FoldersFile, "gone", "state", `"x"`); err == nil {
		t.Error("a folder not in the file was edited")
	}
}

func TestAFolderBlockThatCannotBeEditedInPlaceIsRewritten(t *testing.T) {
	got, err := settings.SetText([]byte(editFolders), settings.FoldersFile, "notes", "service.capacity", `3`)
	want := strings.Replace(editFolders, "[[folder]]\nshort = \"notes\"\npath = \"/n\"\nservice = { extra_flags = [\"--b\"] }\n",
		"[[folder]]\nshort = \"notes\"\npath = \"/n\"\nservice = { capacity = 3, extra_flags = [\"--b\"] }\n", 1)
	edited(t, got, err, want)
}

func TestFoldersAreAddedAndRemovedAsWholeBlocks(t *testing.T) {
	got, err := settings.AppendFolder([]byte(editFolders), []settings.Field{
		{Path: "short", Text: `"new"`}, {Path: "path", Text: `"/x y"`}, {Path: "service.extra_flags", Text: `["--z"]`},
		{Path: "expires", Text: `{ action = "remove", at = "2027-01-01T00:00:00Z" }`},
	})
	edited(t, got, err, editFolders+"\n[[folder]]\nshort = \"new\"\npath = \"/x y\"\n"+
		"expires = { action = \"remove\", at = \"2027-01-01T00:00:00Z\" }\n\n  [folder.service]\n  extra_flags = [\"--z\"]\n")
	if _, err := settings.AppendFolder([]byte(editFolders), []settings.Field{{Path: "short", Text: `"work"`}}); err == nil {
		t.Error("a second folder of the same short name was appended")
	}

	got, err = settings.RemoveFolder([]byte(editFolders), "work")
	edited(t, got, err, "schema = 2\n# the list\n\n[[folder]]\nshort = \"notes\"\npath = \"/n\"\nservice = { extra_flags = [\"--b\"] }\n\n# a closing note\n")

	got, err = settings.RemoveFolder([]byte(editFolders), "notes")
	edited(t, got, err, strings.Replace(editFolders, "\n[[folder]]\nshort = \"notes\"\npath = \"/n\"\nservice = { extra_flags = [\"--b\"] }\n", "", 1))

	if _, err := settings.RemoveFolder([]byte(editFolders), "gone"); err == nil {
		t.Error("a folder not in the file was removed")
	}
}

func TestEditedFilesStillParseAndKeepUnknownKeys(t *testing.T) {
	src := hostTOML + "\n[future]\nthing = 3\n"
	got, err := settings.SetText([]byte(src), settings.HostFile, "", "update.check_interval", `"6h"`)
	if err != nil {
		t.Fatal(err)
	}
	s, rep := registry(t).Parse(files(string(got), "", ""))
	if s == nil || len(rep.Unknown) != 1 || rep.Unknown[0].Path != "future.thing" {
		t.Errorf("unknown keys after the edit: %v %v", rep.Problems, rep.Unknown)
	}
}

func TestValuesSpanningLinesAndQuotedKeysAreEditedWhole(t *testing.T) {
	src := "schema = 2\n\n[blacklist]\n# one per line\nflags = [\n  \"--a\",  # first\n  \"--b # not a comment\",\n]\nsettings = ['x', \"y\"]\n\"odd key\" = \"\"\"\nline one\nline two\"\"\"\nlast = 'it is' # end\n"
	got, err := settings.SetText([]byte(src), settings.HostFile, "", "blacklist.flags", `["--c"]`)
	edited(t, got, err, strings.Replace(src, "[\n  \"--a\",  # first\n  \"--b # not a comment\",\n]", `["--c"]`, 1))
	got, err = settings.SetText([]byte(src), settings.HostFile, "", "blacklist.odd key", `"z"`)
	edited(t, got, err, strings.Replace(src, "\"\"\"\nline one\nline two\"\"\"", `"z"`, 1))
	got, err = settings.SetText([]byte(src), settings.HostFile, "", "blacklist.new key", `1`)
	edited(t, got, err, src+"\"new key\" = 1\n")
}

func TestARewrittenFolderKeepsItsTables(t *testing.T) {
	src := "schema = 2\n[[folder]]\nshort = \"a\"\npath = \"/a\"\nexpires = { at = \"2027-01-01T00:00:00Z\", action = \"remove\" }\n\n  [folder.backup]\n  exclude = true\n\n  [folder.service]\n  extra_flags = [\"--x\"]\n"
	got, err := settings.SetText([]byte(src), settings.FoldersFile, "a", "expires.action", `"disable"`)
	edited(t, got, err, "schema = 2\n[[folder]]\nshort = \"a\"\npath = \"/a\"\nexpires = { action = \"disable\", at = \"2027-01-01T00:00:00Z\" }\n\n  [folder.backup]\n  exclude = true\n\n  [folder.service]\n  extra_flags = [\"--x\"]\n")
	got, err = settings.SetText([]byte("schema = 2\n[[folder]]\nshort = \"a\"\nmessaging = 1\n"), settings.FoldersFile, "a", "messaging.scope", `"folder"`)
	edited(t, got, err, "schema = 2\n[[folder]]\nshort = \"a\"\nmessaging = { scope = \"folder\" }\n")
}

// A list that a person wrote as tables, which TOML has for it, says how it can be changed.
func TestAListWrittenAsTablesSaysHowToWriteIt(t *testing.T) {
	const want = "cannot set defaults.deliver in host.toml: its entries stand there as [[defaults.deliver]]; write the list as deliver = [{...}, {...}] in the table [defaults] of that file, then try again"
	for _, src := range []string{"schema = 2\n\n[[defaults.deliver]]\nway = \"automatic\"\n", "[defaults]\nspawn = \"worktree\"\n\n[[ defaults . deliver ]] # one\nway = \"automatic\"\n\n[usage]\nrecord = true\n"} {
		for _, text := range []string{`[{way = "manual"}]`, ""} {
			if out, err := settings.SetText([]byte(src), settings.HostFile, "", "defaults.deliver", text); err == nil || err.Error() != want {
				t.Errorf("%q to %q: %v\n%s", src, text, err, out)
			}
		}
	}
}
