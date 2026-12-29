package settings_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/schedule"
	"nestbox/internal/settings"
)

// A key that goes by another name in the next form is named anew where it
// stands. What else is in the file, each comment, the order and the keys that
// nestbox does not know among it, stays byte for byte.
func TestAConversionNamesAKeyAnewWhereItStands(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, in, want string }{
		{"in its table", "# mine\n[entry]\n# why\nextra_flags = [\"--verbose\"]   # as asked\ncapacity = 2\n",
			"# mine\n[entry]\n# why\nservice.extra_flags = [\"--verbose\"]   # as asked\ncapacity = 2\n"},
		{"over several lines", "[entry]\n  \"extra_flags\"=[ # two\n    \"--a\", # one\n    \"--b\",\n  ]\n[later]\nx = 1\n",
			"[entry]\n  service.extra_flags=[ # two\n    \"--a\", # one\n    \"--b\",\n  ]\n[later]\nx = 1\n"},
		{"by its whole name", "entry.capacity = 3\nentry . extra_flags = []\nupdate.claude = \"off\"\n",
			"entry.capacity = 3\nentry.service.extra_flags = []\nupdate.claude = \"off\"\n"},
		{"in an inline table", "entry = { capacity = 2, extra_flags = [\"--a, }\"], x = \"}\" } # all\n",
			"entry = { capacity = 2, service.extra_flags = [\"--a, }\"], x = \"}\" } # all\n"},
		{"beside its new table", "[entry]\nextra_flags = [\"--a\"] # one\ncapacity = 2\n\n[entry.service]\nx = 1 # what is this\n",
			"[entry]\ncapacity = 2\n\n[entry.service]\nx = 1 # what is this\nextra_flags = [\"--a\"] # one\n"},
		{"beside its new table inline", "[entry]\nextra_flags = [\"--a\"] # one\nservice = { x = 1 } # what\n",
			"[entry]\nservice = { x = 1, extra_flags = [\"--a\"] } # what # one\n"},
		{"beside its new table, empty", "[entry]\nservice = {}\nextra_flags = [\"--a\"]",
			"[entry]\nservice = { extra_flags = [\"--a\"] }\n"},
		{"all inline", "entry = { service = { x = 1 }, extra_flags = [\"--a\"] }\n", "entry = { service = { x = 1, extra_flags = [\"--a\"] } }\n"},
		{"inline over several lines", "entry = { # all\n  capacity = 2, # two, }\n  extra_flags = [\"--a\"], # one\n}\n",
			"entry = { # all\n  capacity = 2, # two, }\n  service.extra_flags = [\"--a\"], # one\n}\n"},
		{"inline over several lines, beside its new table", "entry = {\n  service = {\n    x = 1 # x\n  }, # two\n  extra_flags = [\"--a\"]\n}\n",
			"entry = {\n  service = {\n    x = 1 # x\n, extra_flags = [\"--a\"] }, # two\n  \n}\n"},
		{"lines of another system", "[entry]\r\nextra_flags = []\r\n# end\r\n", "[entry]\r\nservice.extra_flags = []\r\n# end\r\n"},
		{"a value that no version took", "[entry.extra_flags]\nx = 1 # odd\n[log]\n", "[entry.service.extra_flags]\nx = 1 # odd\n[log]\n"},
		{"of other tables", "extra_flags = 1\n[folder]\nextra_flags = 2\n[x.entry]\nextra_flags = 3\n[[entrys]]\nextra_flags = 4\n[\"entry.extra_flags\"]\ny = 5\n",
			"extra_flags = 1\n[folder]\nextra_flags = 2\n[x.entry]\nextra_flags = 3\n[[entrys]]\nextra_flags = 4\n[\"entry.extra_flags\"]\ny = 5\n"},
		{"a name with a dot in it", "[entry]\n\"service.extra_flags\" = 1\nextra_flags = [] # one\n", "[entry]\n\"service.extra_flags\" = 1\nservice.extra_flags = [] # one\n"},
		{"the new name alone", "[entry.service]\nextra_flags = [\"--a\"]\n", "[entry.service]\nextra_flags = [\"--a\"]\n"},
	} {
		for _, mark := range []string{"", bom} {
			got, notes, err := settings.Convert(settings.HostFile, []byte(mark+"schema = 1\n"+c.in), 1)
			if want := mark + "schema = 2\n" + c.want; err != nil || string(got) != want {
				t.Errorf("%s:\n%s\nwant\n%s\n%v", c.name, got, want, err)
			}
			if len(notes) > 0 {
				t.Errorf("%s: noted %+v", c.name, notes)
			}
		}
	}
	// The key is the host's and the entry's, whatever another file has.
	const other = "[entry]\nextra_flags = []\n"
	if got, _, err := settings.Convert(settings.RulesFile, []byte("schema = 1\n"+other), 1); err != nil || string(got) != "schema = 2\n"+other {
		t.Errorf("rules.toml: %q %v", got, err)
	}
}

// The list of the parts that are logged in more detail names the versions once where
// it had one of the parts they were before; the rest of it stays in its order. The
// same goes for a value by itself, as a change holds it.
func TestAConversionNamesTheVersionsInTheDebugSetting(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, want string }{
		{`["claudever", "selfupdate", "folder:web"]`, `["versions", "folder:web"]`},
		{`["folder:web", "selfupdate"]`, `["folder:web", "versions"]`},
		{`["claudedist"]`, `["versions"]`},
		{`["versions", "claudever"]`, `["versions"]`},
		{`["keeper", "folder:claudever", "*"]`, `["keeper", "folder:claudever", "*"]`},
		{`["keeper", "keeper"]`, `["keeper", "keeper"]`},
		{`[]`, `[]`},
		{`"claudever"`, `"claudever"`}, // no version took it
	} {
		text := func(form, value string) string {
			return "schema = " + form + "\n# mine\n[log]\ndebug = " + value + " # why\nfile_mb = 3\n"
		}
		got, notes, err := settings.Convert(settings.HostFile, []byte(text("1", c.in)), 1)
		if err != nil || len(notes) > 0 || string(got) != text("2", c.want) {
			t.Errorf("%s:\n%s\n%v %v", c.in, got, notes, err)
		}
		if got := settings.NowWritten("log.debug", c.in, 1); got != c.want {
			t.Errorf("the value %s: %s, want %s", c.in, got, c.want)
		}
	}
	for _, c := range []struct{ in, want string }{
		{"[ # two\n  \"claudever\", # Claude Code\n  'selfupdate' , # its own\n  \"folder:web\", # \"selfupdate\"\n]",
			"[ # two\n  \"versions\", # Claude Code\n   # its own\n  \"folder:web\", # \"selfupdate\"\n]"},
		{"[\n  \"keeper\", # claudever\n  \"selfupdate\"\n]", "[\n  \"keeper\", # claudever\n  \"versions\"\n]"},
		{"[\n  \"claudever\",\n  \"keeper\",\n]", "[\"versions\", \"keeper\"]"},
	} {
		got, _, err := settings.Convert(settings.HostFile, []byte("schema = 1\n[log]\ndebug = "+c.in+"\n"), 1)
		if want := "schema = 2\n[log]\ndebug = " + c.want + "\n"; err != nil || string(got) != want {
			t.Errorf("over several lines:\n%s\nwant\n%s\n%v", got, want, err)
		}
	}
}

// Of a key that is there under both names the one in force was the former one:
// the other had no effect. It stays readable, as a comment where it had lines of
// its own, and is told.
func TestOfAKeyUnderBothNamesTheOneInForceStays(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, in, want, had string }{
		{"in one table", "[entry]\nservice.extra_flags = [\"--b\"] # later\nextra_flags = [\"--a\"] # now\n",
			"[entry]\n# service.extra_flags = [\"--b\"] # later\nservice.extra_flags = [\"--a\"] # now\n", `entry.service.extra_flags = ["--b"]`},
		{"in the new table, over lines", "[entry]\nextra_flags = [\"--a\"] # now\n\n[entry.service]\nextra_flags = [ # later\n  \"--b\",\n]\nx = 1\n",
			"[entry]\n\n[entry.service]\n# extra_flags = [ # later\n#   \"--b\",\n# ]\nx = 1\nextra_flags = [\"--a\"] # now\n", `entry.service.extra_flags = ["--b"]`},
		{"inline", "entry = { extra_flags = [\"--a\"], service = { extra_flags = [\"--b\"], x = 1 } }\n",
			"entry = { service = { x = 1, extra_flags = [\"--a\"] } }\n", `entry.service.extra_flags = ["--b"]`},
		{"in the way", "[entry]\nservice = \"mine\" # odd\nextra_flags = [\"--a\"]\n",
			"[entry]\n# service = \"mine\" # odd\nservice.extra_flags = [\"--a\"]\n", `entry.service = "mine"`},
		{"a list of tables in the way", "[entry]\nextra_flags = [\"--a\"]\n\n[[entry.service]]\n# one\nx = 1\n\n[log]\n",
			"[entry]\nservice.extra_flags = [\"--a\"]\n\n# [[entry.service]]\n# one\n# x = 1\n\n[log]\n", `entry.service = [{ x = 1 }]`},
		{"a table under its name", "[entry]\nextra_flags = [\"--a\"]\n[entry.service.extra_flags]\nx = 1\n[log]\n",
			"[entry]\nservice.extra_flags = [\"--a\"]\n# [entry.service.extra_flags]\n# x = 1\n[log]\n", `entry.service.extra_flags = { x = 1 }`},
		{"the same value", "[entry]\nextra_flags = [\"--a\"]\nservice.extra_flags = [ \"--a\" ]\n",
			"[entry]\nservice.extra_flags = [\"--a\"]\n# service.extra_flags = [ \"--a\" ]\n", ""},
	} {
		got, notes, err := settings.Convert(settings.HostFile, []byte("schema = 1\n"+c.in), 1)
		if err != nil || string(got) != "schema = 2\n"+c.want {
			t.Errorf("%s:\n%s\nwant\n%s\n%v", c.name, got, "schema = 2\n"+c.want, err)
		}
		var want []settings.Note
		if c.had != "" {
			const became = ", which had no effect, is taken out of host.toml: what entry.extra_flags was set to, which was in force, has that name now."
			name, _, _ := strings.Cut(c.had, " = ")
			want = []settings.Note{{Key: "entry.service.extra_flags", Text: c.had + became, Bare: name + became}}
		}
		if !slices.Equal(notes, want) {
			t.Errorf("%s: noted %+v", c.name, notes)
		}
	}
}

func TestAConversionWritesATimeOfDayAsEveryReaderTakesIt(t *testing.T) {
	t.Parallel()
	in := "schema = 1\n[backup]\nschedule = '+3:30' # early\ndestination = \"/b\"\n"
	want := "schema = 2\n[backup]\nschedule = \"03:30\" # early\ndestination = \"/b\"\n"
	if got, notes, err := settings.Convert(settings.HostFile, []byte(in), 1); err != nil || string(got) != want || len(notes) > 0 {
		t.Errorf("%q %v %v", got, notes, err)
	}
	for _, text := range []string{`'03:30'`, `"3:30"`, `"25:00"`, `7`, `["+3:30"]`} { // right already, or refused by both forms
		in := "schema = 2\n[backup]\nschedule = " + text + "\n"
		if got, _, err := settings.Convert(settings.HostFile, []byte(strings.Replace(in, "2", "1", 1)), 1); err != nil || string(got) != in {
			t.Errorf("%s: %q %v", text, got, err)
		}
	}
	// Whatever the first form took, and nothing else.
	const signs = "+-0123459 "
	var halves []string
	for _, a := range signs {
		for _, b := range signs {
			halves = append(halves, string(a)+string(b))
		}
	}
	for _, h := range halves {
		for _, m := range halves {
			hour, err1 := strconv.Atoi(h)
			minute, err2 := strconv.Atoi(m)
			took := err1 == nil && err2 == nil && hour >= 0 && hour <= 23 && minute >= 0 && minute <= 59
			now := settings.NowWritten("backup.schedule", strconv.Quote(h+":"+m), 1)
			read, err := schedule.ReadTime(strings.Trim(now, `"`))
			if took != (err == nil) || took && read != hour*60+minute || !took && now != strconv.Quote(h+":"+m) {
				t.Fatalf("%s:%s is %s: %d %v", h, m, now, read, err)
			}
		}
	}
}

// Where the name that a key has in the next form was written before, or something
// that is in its way, that had no effect.
func TestWhatStoodWhereAKeyGoesIsKnownByIt(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{"entry.service.extra_flags": "entry.extra_flags", "entry.service": "entry.extra_flags",
		"entry.service.extra_flags.x": "entry.extra_flags", "entry.service.x": "", "entry.extra_flags": "", "backup.schedule": "", "": ""} {
		if got := settings.GivenTo(settings.HostFile, path, 1); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
	if got := settings.GivenTo(settings.FoldersFile, "entry.service.extra_flags", 1); got != "" {
		t.Errorf("in another file: %q", got)
	}
}

func TestNamesAndValuesThatAreKeptElsewhereAreConvertedAlike(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"entry.extra_flags": "entry.service.extra_flags", "folder.service.extra_flags": "folder.service.extra_flags",
		"backup.schedule": "backup.schedule", "": ""} {
		if got := settings.NowNamed(name, 1); got != want {
			t.Errorf("%s is %s", name, got)
		}
	}
	for _, c := range []struct{ name, text, want string }{
		{"backup.schedule", `"+3:30"`, `"03:30"`}, {"backup.schedule", `'03:+5'`, `"03:05"`}, {"backup.schedule", `+3:30`, `03:30`},
		{"backup.schedule", `03:30`, `03:30`}, {"backup.schedule", `"03:30"`, `"03:30"`}, {"backup.schedule", ``, ``}, {"backup.schedule", `soon`, `soon`},
		{"entry.extra_flags", `["+3:30"]`, `["+3:30"]`}, {"host_name", `"+3:30"`, `"+3:30"`},
	} {
		if got := settings.NowWritten(c.name, c.text, 1); got != c.want {
			t.Errorf("%s = %s is %s, want %s", c.name, c.text, got, c.want)
		}
	}
	for _, c := range []struct {
		f          settings.File
		path, name string
	}{{settings.HostFile, "entry.spawn", "entry.spawn"}, {settings.FoldersFile, "service.extra_flags", "folder.service.extra_flags"}, {settings.RulesFile, "limits", "rules.limits"}} {
		if f, path := settings.PathOf(c.name); f != c.f || path != c.path || settings.NameAt(c.f, c.path) != c.name {
			t.Errorf("%s: %v %s", c.name, f, path)
		}
	}
}

// A later form can name a key of each folder anew, and a list that people write
// as tables of its own.
func TestAKeyOfEveryFolderIsConvertedInEachEntry(t *testing.T) {
	t.Parallel()
	const in = "schema = 2\n# the list\n\n[[folder]]\nshort = \"a\"\nwords = [\"x\"] # one\n\n# the second\n[[folder]]\nshort = \"b\"\n\n" +
		"  [[folder.words]]\n  kind = \"k\" # two\n\n[[folder]]\nshort = \"c\"\n# no words\n\n[words]\nx = 1\n"
	got, notes := settings.ConvertKeys(in, settings.FoldersFile, "folder.words", "folder.terms", nil)
	want := strings.NewReplacer("\nwords = [", "\nterms = [", "[[folder.words]]", "[[folder.terms]]").Replace(in)
	if got != want || len(notes) > 0 {
		t.Errorf("%s\nwant\n%s\n%v", got, want, notes)
	}
	// With another value, what stood there as tables becomes a comment.
	got, notes = settings.ConvertKeys(in, settings.FoldersFile, "folder.words", "folder.terms", func(raw any) (any, bool) {
		return []any{fmt.Sprintf("%T", raw)}, true
	})
	want = strings.NewReplacer("\nwords = [\"x\"]", "\nterms = [\"[]interface {}\"]", "short = \"b\"\n", "short = \"b\"\nterms = [\"[]map[string]interface {}\"]\n",
		"  [[folder.words]]\n  kind", "#   [[folder.words]]\n#   kind").Replace(in)
	if got != want || len(notes) > 0 {
		t.Errorf("%s\nwant\n%s\n%v", got, want, notes)
	}
	// Into another table than the one it was in.
	got, _ = settings.ConvertKeys("[a]\nx = 1 # one\ny = 2\n\n[b]\nz = 3\n", settings.HostFile, "a.x", "b.x", nil)
	if want := "[a]\ny = 2\n\n[b]\nz = 3\nx = 1 # one\n"; got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
	// A key whose place is not found stays, and that is said.
	odd := "[a]\n\"\\u0078\" = 1\n"
	if got, notes = settings.ConvertKeys(odd, settings.HostFile, "a.x", "a.y", nil); got != odd ||
		len(notes) != 1 || notes[0].Key != "a.x" || !strings.HasSuffix(notes[0].Text, "does not count any more; set a.y again.") {
		t.Errorf("%q %+v", got, notes)
	}
}

// Files as people write them, put together at random: each converts, holds the
// same settings afterwards, and keeps its comments.
func TestAnyFileConvertsWithItsValuesAndComments(t *testing.T) {
	t.Parallel()
	for part := range uint64(4) {
		t.Run(fmt.Sprint("part ", part), func(t *testing.T) { t.Parallel(); convertsAnyFile(t, part, 750) })
	}
}

func convertsAnyFile(t *testing.T, seed uint64, many int) {
	r := rand.New(rand.NewPCG(1, seed))
	pick := func(of ...string) string { return of[r.IntN(len(of))] }
	for n := range many {
		var b strings.Builder
		comments := 0
		comment := func() string {
			if r.IntN(3) == 0 {
				comments++
				return fmt.Sprintf(" # c%d.", comments)
			}
			return ""
		}
		line := func(s string) { b.WriteString(pick("", "", "  ", "\t") + s + comment() + pick("\n", "\n", "\n\n")) }
		b.WriteString("schema = 1\n")
		flags := pick(`["--now"]`, "[ \"--now\" ]", "[\n  \"--now\", # in it\n]", `['--now']`)
		one := pick(`["--now"]`, `['--now',]`, `[ "--now" ]`)
		other := pick("", "", "", "a", "b", "c")
		switch r.IntN(4) {
		case 0:
			line(pick("entry.extra_flags", `entry."extra_flags"`, "'entry' . extra_flags") + pick(" = ", "=") + flags)
			switch other {
			case "a":
				line(`entry.service.extra_flags = ["--later"]`)
			case "b":
				line(`entry.service.x = 1`)
			case "c":
				line(`entry.service = { x = 1 }`)
			}
		case 1:
			members := []string{"extra_flags = " + one, "capacity = 3"}
			switch other {
			case "a":
				members = append(members, `service = { extra_flags = ["--later"], x = "a, } b" }`)
			case "b":
				members = append(members, `service.x = 1`)
			case "c":
				members = append(members, `service = {}`)
			}
			r.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] })
			line("entry = " + pick("{", "{ ", "{\n # in it\n ") + strings.Join(members, pick(",", ", ", " , ", ",\n", ", # and,\n")) + pick("}", " }", "\n}", " # last }\n}"))
		default:
			after := ""
			line("[" + pick("entry", " entry ", `"entry"`) + "]")
			lines := []string{"extra_flags = " + flags, "capacity = 3", "unknown = \"\"\"\nextra_flags = 1\n\"\"\""}
			switch other {
			case "a":
				lines = append(lines, `service.extra_flags = ["--later"]`)
			case "b":
				lines = append(lines, `service = { x = 1 }`)
			case "c":
				after = "[entry.service]"
			}
			r.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })
			for _, l := range lines {
				line(l)
			}
			if after != "" {
				line(after)
				line(pick("x = 1", `extra_flags = ["--later"]`))
			}
		}
		line("[backup]")
		line(`schedule = "+3:30"`)
		in := b.String()
		if r.IntN(4) == 0 {
			in = strings.ReplaceAll(in, "\n", "\r\n")
		}
		got, _, err := settings.Convert(settings.HostFile, []byte(in), 1)
		if err != nil {
			t.Fatalf("%d: %v of\n%s", n, err, in)
		}
		s, rep := registryOfFormer(t).Parse(files(string(got), "", ""))
		if s == nil {
			t.Fatalf("%d: %v of\n%s\nfrom\n%s", n, rep.Problems, got, in)
		}
		if f := formerFlags.Get(s); !slices.Equal(f, []string{"--now"}) || formerTime.Get(s) != "03:30" {
			t.Fatalf("%d: %q %q in\n%s\nfrom\n%s", n, f, formerTime.Get(s), got, in)
		}
		for c := 1; c <= comments; c++ {
			if !strings.Contains(string(got), fmt.Sprintf("# c%d.", c)) {
				t.Fatalf("%d: the comment %d is gone:\n%s\nfrom\n%s", n, c, got, in)
			}
		}
	}
}

var (
	formerFlags = settings.Strings("entry.service.extra_flags", []string{}, decl.Entry, settings.Doc("flags"))
	formerTime  = settings.String("backup.schedule", "03:30", decl.Host, settings.Doc("time"))
)

func registryOfFormer(t *testing.T) *settings.Registry {
	t.Helper()
	r, err := settings.NewRegistry(formerFlags, formerTime)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
