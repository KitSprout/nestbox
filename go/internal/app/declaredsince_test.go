package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"nestbox/internal/clocktest"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/releases"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// writeDeclaredEnv names a release in testdata/releases, once, when its data was
// made: TestWriteWhatAReleaseDeclared then writes what the program declares beside
// that data. It is run in the source of that very release.
const writeDeclaredEnv = "RELEASES_WRITE_DECLARED"

// declared is what a release declared that others rely on after it: the user's
// settings files, permission rules and scripts, and its own stored data.
type declared struct {
	Settings   map[string]declaredKey    `json:"settings"`
	Answers    map[string]declaredAnswer `json:"answers"` // by the command whose JSON it is
	Formats    map[string]int            `json:"formats"` // the form each stored format is written in
	Operations map[string]string         `json:"operations"`
	Events     map[string]string         `json:"events"`
	Tools      []string                  `json:"tools"`
}

type declaredKey struct {
	Scope   string `json:"scope"`
	Values  string `json:"values"` // what it takes, in words
	Default string `json:"default"`
	Off     bool   `json:"off,omitempty"`       // it takes "off"
	Without bool   `json:"no_effect,omitempty"` // it is reserved, or its value lies in no settings file
}

type declaredAnswer struct {
	Schema int               `json:"schema"`
	Fields map[string]string `json:"fields"` // the type in words, by the path
	// Verbose are those of the fields that only --verbose gives.
	Verbose []string `json:"verbose,omitempty"`
}

// declares is what decls declare.
func declares(t *testing.T, decls []*decl.Decl) declared {
	t.Helper()
	out := declared{Settings: map[string]declaredKey{}, Answers: map[string]declaredAnswer{}, Formats: map[string]int{},
		Operations: map[string]string{}, Events: map[string]string{}}
	for _, d := range decls {
		for _, k := range d.Keys() {
			out.Settings[k.Name()] = declaredKey{k.Scope().String(), k.Values(), k.Default(), k.OffAllowed(), k.Reserved() != "" || settings.Elsewhere(k)}
		}
		for _, c := range d.Commands() {
			if c.JSON != nil {
				out.Answers[c.Name] = formDeclared(t, c)
			}
		}
		for _, f := range d.Formats() {
			out.Formats[f.Name] = f.Writes
		}
		for _, o := range d.Ops() {
			out.Operations[o.Name] = o.Kind.String()
		}
		for _, c := range d.Codes() {
			out.Events[c.Name()] = c.Kind().String()
		}
		for _, x := range d.Tools() {
			out.Tools = append(out.Tools, x.Name)
		}
	}
	return out
}

// ownNumber are the numbers of the answers that have one of their own and not in their
// declaration: a line of the log, the contract with extensions.
var ownNumber = map[string]int{"logs": logx.FormatVersion, "report": manifest.Interface}

func formDeclared(t *testing.T, c decl.Command) declaredAnswer {
	t.Helper()
	form, err := c.Form()
	if err != nil {
		t.Fatal(err)
	}
	a := declaredAnswer{Schema: form.Schema, Fields: map[string]string{}}
	if number, ok := ownNumber[c.Name]; ok {
		a.Schema = number
	}
	var add func(before string, fields []decl.FormField)
	add = func(before string, fields []decl.FormField) {
		for _, x := range fields {
			path := before + x.Name
			a.Fields[path] = x.Kind
			if x.Verbose {
				a.Verbose = append(a.Verbose, path)
			}
			if x.List {
				path += "[]"
			}
			add(path+".", x.Fields)
		}
	}
	add("", form.Fields)
	return a
}

// askedAcross are the operations that a program of any release before asks this one
// for: its hooks, in a session that was open during the update, and its own
// "nestbox update", which follows the update to its end.
var askedAcross = []string{coredecl.OpSignal, "update_follow", "update_cancel"}

// undone says, by what it is about, what of a release's declarations is gone or means
// something else in this program, and nothing carries it over: "setting log.debug".
// version is the release's, decls this program's, now what they declare and reads the
// forms its release.json says it reads. That a key or a tool is carried over to the right
// one, and that a word in an answer still means what it did, no comparison of names can
// tell.
func undone(version string, was, now declared, decls []*decl.Decl, reads map[string]int) map[string]string {
	out := map[string]string{}
	bad := func(what, format string, a ...any) { out[what] = fmt.Sprintf(format, a...) }

	keys := map[string]decl.Key{}
	converters := map[string]bool{}
	for _, d := range decls {
		for _, k := range d.Keys() {
			keys[k.Name()] = k
		}
		for _, c := range d.Converters() {
			converters[fmt.Sprint(c.Format, " ", c.From)] = true
		}
	}
	for name, k := range was.Settings {
		what, key, value, gone := "setting "+name, name, k.Default, false
		for form := was.Formats["settings"]; form < now.Formats["settings"] && !gone; form++ {
			value = settings.NowWritten(key, value, form)
			key, gone = settings.NowNamed(key, form), settings.Gone(key, form)
		}
		if gone {
			continue
		}
		is, there := now.Settings[key]
		switch {
		case !there:
			bad(what, "no key has the name %s, and no line of settings/former.go converts it", key)
		case is.Scope != k.Scope:
			bad(what, "%s was a setting of %s and is one of %s", key, k.Scope, is.Scope)
		case k.Off && !is.Off:
			bad(what, `%s does not take "off" any more`, key)
		case is.Without && !k.Without:
			bad(what, "%s has no effect any more where a settings file has it", key)
		case key == name && is.Values != k.Values:
			bad(what, "it took %s and takes %s", k.Values, is.Values)
		case isValue(value):
			if _, err := settings.ParseText(keys[key], value); err != nil {
				bad(what, "its default of then, %s, is refused: %v", value, err)
			}
		}
		// Who never set a key gets the default of now. That of rules.schema is the form
		// that the settings files are written in, which the formats have.
		if there && value != is.Default && key != "rules.schema" {
			bad("default "+name, "it was %s and is %s", value, is.Default)
		}
	}

	for name, a := range was.Answers {
		is, there := now.Answers[name]
		switch {
		case !there:
			bad("answer "+name, "nestbox %s --json has no documented form", name)
			continue
		case is.Schema < a.Schema:
			bad("answer "+name, "its number was %d and is %d", a.Schema, is.Schema)
			continue
		case is.Schema > a.Schema:
			continue // a reader sees that it is another form
		}
		for path, kind := range a.Fields {
			what := "field " + name + " " + path
			switch now, there := is.Fields[path]; {
			case !there:
				bad(what, "it is gone, and the answer still has the number %d", a.Schema)
			case !readAs(kind, now):
				bad(what, "it was %q and is %q, and the answer still has the number %d", kind, now, a.Schema)
			case slices.Contains(is.Verbose, path) && !slices.Contains(a.Verbose, path):
				bad(what, "only --verbose gives it now, and the answer still has the number %d", a.Schema)
			}
		}
	}

	for name, form := range was.Formats {
		what, is := "format "+name, now.Formats[name]
		if is < form {
			bad(what, "it was written in form %d, and this program writes form %d (0: it has none)", form, is)
			continue
		}
		if reads[name] < is {
			bad(what, "release.json says that form %d is read, and this program writes form %d", reads[name], is)
		}
		for from := form; from < is; from++ {
			if !converters[fmt.Sprint(name, " ", from)] {
				bad(what, "no converter takes its form %d", from)
			}
		}
	}

	// The sessions of a release from which a host comes with its services running go on
	// asking for its operations. Those of an earlier one are refused with the reason, but
	// for what askedAcross names.
	goesOn := releases.Compare(version, releases.Declared(version, "").MinimumCompatible) >= 0
	for name, kind := range was.Operations {
		if is := now.Operations[name]; is != kind && (goesOn || slices.Contains(askedAcross, name)) {
			bad("operation "+name, "it was of the kind %q and is of %q, and programs of %s still ask for it", kind, is, version)
		}
	}
	for code, kind := range was.Events {
		if is, there := now.Events[code]; there && is != kind {
			bad("event "+code, "it was of the kind %s and is of %s", kind, is)
		} // one that is gone is looked for in the data itself
	}
	for _, tool := range was.Tools {
		is, former := coredecl.FormerTools[tool]
		if !former {
			is = tool
		}
		if !slices.Contains(now.Tools, is) {
			bad("tool "+tool, "no tool has the name %s, and coredecl.FormerTools leads to none", is)
		}
	}
	return out
}

// isValue says whether the text of a default is a value as a settings file writes it:
// it can be words too, such as unset.
func isValue(text string) bool {
	_, err := toml.Decode("v = "+text, &map[string]any{})
	return err == nil
}

// readAs says whether who reads a field of the type was, in words, still can where it
// is of the type now: the same, or one that leaves out that it can lack a value.
func readAs(was, now string) bool {
	return was == now || was == "any" || was == now+" or null" || was == now+", may be absent" || was == now+" or empty"
}

// leftCodes gives, for a database of a release that has an event of each code, which are
// given with their kinds, those
// codes that its events still have once this program works on it.
func leftCodes(t *testing.T, version string, codes map[string]string) []string {
	t.Helper()
	lay := releaseLocation(t, version)
	fill := []string{`DELETE FROM events`}
	for code, kind := range codes {
		fill = append(fill, fmt.Sprintf(`INSERT INTO events (code, kind, host, content_key, dedupe_key, state, what, todo, started_at, updated_at, ended_at)
			VALUES ('%s', '%s', 'studio', 'of %[1]s', 'of %[1]s', 'resolved', '', '', 1, 1, 1)`, code, kind))
	}
	execRaw(t, lay, fill...)
	convertData(t, newSwitching(lay))
	migrated(t, lay)
	return queryAll(t, openRaw(t, lay.DB()), `SELECT DISTINCT code FROM events ORDER BY code`)
}

// migrated brings the tables to those of now: a step that needs no other form is run by a
// warden's start.
func migrated(t *testing.T, lay layout.Layout) {
	t.Helper()
	db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "0.5.0", Clock: clocktest.New(switchTime)})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, d := range programDecls() {
		if d.Module() != "store" {
			if err := db.Migrate(store.Module{Name: d.Module(), Migrations: d.Migrations()}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// onPurpose reads the lines of a release's changed.txt: what this program did away
// with on purpose, and why.
func onPurpose(text string) (map[string]string, error) {
	out := map[string]string{}
	for l := range strings.Lines(text) {
		if l = strings.TrimSpace(l); l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		what, why, _ := strings.Cut(l, ": ")
		if why == "" || out[what] != "" {
			return nil, fmt.Errorf("the line %q gives no reason, or its first words stand there twice", l)
		}
		out[what] = why
	}
	return out, nil
}

// notTold compares what is undone with the lines of changed.txt: what has no line, and
// the lines that nothing needs.
func notTold(undone, purpose map[string]string) (missing, stale []string) {
	for what, says := range undone {
		if purpose[what] == "" {
			missing = append(missing, what+": "+says)
		}
	}
	for what := range purpose {
		if undone[what] == "" {
			stale = append(stale, what)
		}
	}
	slices.Sort(missing)
	slices.Sort(stale)
	return missing, stale
}

func readDeclared(t *testing.T, version string) declared {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(releasesDir, version, "declared.json"))
	if err != nil {
		t.Fatalf("what %s declared is not there; docs/development.md says how it is made: %v", version, err)
	}
	var was declared
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&was); err != nil {
		t.Fatalf("%s: %v", version, err)
	}
	if len(was.Settings)*len(was.Answers)*len(was.Formats)*len(was.Operations)*len(was.Events)*len(was.Tools) == 0 {
		t.Fatalf("%s declared nothing of one kind", version)
	}
	return was
}

// What a release declared is there in this program, is carried over by it, or stands in
// that release's changed.txt with the reason why not.
func TestWhatEachReleaseDeclaredIsThereOrCarriedOver(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(releasesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		t.Run(e.Name(), func(t *testing.T) {
			t.Parallel()
			version, decls := e.Name(), programDecls()
			was, now := readDeclared(t, version), declares(t, decls)
			b, err := os.ReadFile(filepath.Join(releasesDir, version, "changed.txt"))
			if err != nil {
				t.Fatal(err)
			}
			purpose, err := onPurpose(string(b))
			if err != nil {
				t.Fatalf("changed.txt: %v", err)
			}
			tell := func(found map[string]string) {
				if missing, _ := notTold(found, purpose); len(missing) > 0 {
					t.Errorf("%s declared this, and neither the program nor changed.txt has an answer to it:\n%s", version, strings.Join(missing, "\n"))
				}
			}
			found := undone(version, was, now, decls, releases.Declared(version, "").Reads)
			tell(found) // before the data is converted, which can fail for one of them

			// An event's code can get its new name wherever the data is brought up.
			const never = "code_of_no_program"
			gone := map[string]string{}
			codes := maps.Clone(was.Events)
			codes[never] = decl.ActionEvent.String()
			for _, code := range leftCodes(t, version, codes) {
				if _, there := now.Events[code]; !there {
					gone["event "+code] = "no code has the name, and events of it stay in the data"
				}
			}
			if gone["event "+never] == "" {
				t.Error("an event of a code that is gone is not found")
			}
			delete(gone, "event "+never)
			tell(gone)

			maps.Copy(found, gone)
			if _, stale := notTold(found, purpose); len(stale) > 0 {
				t.Errorf("lines of changed.txt that nothing needs:\n%s", strings.Join(stale, "\n"))
			}
		})
	}
}

// Each way in which a declaration can go or change with nothing to carry it over is
// found and named, and what is carried over is not.
func TestWhatIsGoneSinceAReleaseIsNamed(t *testing.T) {
	t.Parallel()
	spool := decl.New("later")
	spool.Converter(decl.Converter{Format: "spool", From: 1})
	key := func(d declared, name string, change func(*declaredKey)) {
		k := d.Settings[name]
		change(&k)
		d.Settings[name] = k
	}
	for name, c := range map[string]struct {
		change  func(was, now declared)
		version string // of the release; "" for one whose sessions go on
		more    *decl.Decl
		what    string // "" for what is carried over
		also    string // what is found beside it
		says    string
	}{
		"nothing changed": {change: func(was, now declared) {}},
		"a key renamed": {what: "setting backup.schedule", says: "no key has the name backup.schedule", change: func(was, now declared) {
			now.Settings["backup.time"] = now.Settings["backup.schedule"]
			delete(now.Settings, "backup.schedule")
		}},
		"a key renamed with its line": {change: func(was, now declared) {
			was.Formats["settings"] = 1
			was.Settings["entry.extra_flags"] = was.Settings["entry.service.extra_flags"]
			delete(was.Settings, "entry.service.extra_flags")
		}},
		"a key that the next form has no more": {change: func(was, now declared) {
			was.Formats["settings"] = 1
			was.Settings["inbox.claim_warn_after"] = declaredKey{Scope: "host", Default: `"1h"`}
		}},
		"a key of another scope": {what: "setting backup.schedule", says: "of host and is one of folder", change: func(was, now declared) {
			key(now, "backup.schedule", func(k *declaredKey) { k.Scope = "folder" })
		}},
		"a key that takes no off": {what: "setting backup.schedule", says: `"off"`, change: func(was, now declared) {
			key(was, "backup.schedule", func(k *declaredKey) { k.Off = true })
		}},
		"a key without effect": {what: "setting backup.schedule", says: "no effect", change: func(was, now declared) {
			key(now, "backup.schedule", func(k *declaredKey) { k.Without = true })
		}},
		"a value less that a key takes": {what: "setting update.claude", says: "and takes", change: func(was, now declared) {
			key(now, "update.claude", func(k *declaredKey) { k.Values = "one of off" })
		}},
		"another default": {what: "default backup.schedule", says: `it was "04:30" and is "03:30"`, change: func(was, now declared) {
			key(was, "backup.schedule", func(k *declaredKey) { k.Default = `"04:30"` })
		}},
		"another default of a key that takes less": {what: "setting update.claude", also: "default update.claude", says: "and takes", change: func(was, now declared) {
			key(now, "update.claude", func(k *declaredKey) { k.Values, k.Default = "one of off", `"off"` })
		}},
		"a value refused": {what: "setting backup.schedule", also: "default backup.schedule", says: `"soon", is refused`, change: func(was, now declared) {
			key(was, "backup.schedule", func(k *declaredKey) { k.Default = `"soon"` })
		}},
		"a field gone": {what: "field folders rows[].path", says: "gone", change: func(was, now declared) {
			delete(now.Answers["folders"].Fields, "rows[].path")
		}},
		"a field of another type": {what: "field folders rows[].path", says: `"text" and is "number"`, change: func(was, now declared) {
			was.Answers["folders"].Fields["rows[].path"] = "text"
			now.Answers["folders"].Fields["rows[].path"] = "number"
		}},
		"a field that can lack its value now": {what: "field folders rows[].path", says: "or null", change: func(was, now declared) {
			was.Answers["folders"].Fields["rows[].path"] = "text"
			now.Answers["folders"].Fields["rows[].path"] = "text or null"
		}},
		"a field that never lacks it now": {change: func(was, now declared) {
			was.Answers["folders"].Fields["rows[].path"] = "text or null"
			now.Answers["folders"].Fields["rows[].path"] = "text"
		}},
		"a field for --verbose alone": {what: "field folders rows[].path", says: "--verbose", change: func(was, now declared) {
			a := now.Answers["folders"]
			a.Verbose = append(a.Verbose, "rows[].path")
			now.Answers["folders"] = a
		}},
		"a field more": {change: func(was, now declared) { now.Answers["folders"].Fields["rows[].later"] = "text" }},
		"a field gone and the number raised": {change: func(was, now declared) {
			a := now.Answers["folders"]
			delete(a.Fields, "rows[].path")
			a.Schema++
			now.Answers["folders"] = a
		}},
		"a number lower than it was": {what: "answer folders", says: "its number was", change: func(was, now declared) {
			a := now.Answers["folders"]
			a.Schema--
			now.Answers["folders"] = a
		}},
		"an answer without a form":                       {what: "answer folders", says: "no documented form", change: func(was, now declared) { delete(now.Answers, "folders") }},
		"a format raised without a converter":            {what: "format spool", says: "no converter takes its form 1", change: func(was, now declared) { now.Formats["spool"] = 2 }},
		"one raised that release.json lacks":             {what: "format spool", says: "release.json", more: spool, change: func(was, now declared) { now.Formats["spool"] = 2 }},
		"a format gone":                                  {what: "format spool", says: "it has none", change: func(was, now declared) { delete(now.Formats, "spool") }},
		"an operation gone":                              {what: "operation status_show", says: "programs of 0.5.0 still ask for it", change: func(was, now declared) { delete(now.Operations, "status_show") }},
		"one gone that nothing of that release asks for": {version: "0.4.1", change: func(was, now declared) { delete(now.Operations, "status_show") }},
		"one gone that its nestbox update follows":       {version: "0.4.1", what: "operation update_follow", says: "programs of 0.4.1 still ask for it", change: func(was, now declared) { delete(now.Operations, "update_follow") }},
		"an event of another kind":                       {what: "event disk_low", says: "of the kind action and is of record", change: func(was, now declared) { now.Events["disk_low"] = "record" }},
		"a tool gone":                                    {what: "tool whoami", says: "no tool has the name whoami", change: func(was, now declared) { now.Tools[slices.Index(now.Tools, "whoami")] = "session_whoami" }},
	} {
		t.Run(name, func(t *testing.T) {
			decls := programDecls()
			was, now := declares(t, decls), declares(t, decls)
			c.change(was, now)
			if c.more != nil {
				decls = append(decls, c.more)
			}
			version := c.version
			if version == "" {
				version = releases.Declared("9.9.9", "").MinimumCompatible
			}
			found := undone(version, was, now, decls, releases.Declared(version, "").Reads)
			if c.also != "" && found[c.also] == "" {
				t.Errorf("found %v, want %q too", found, c.also)
			}
			delete(found, c.also)
			if c.what == "" && len(found) > 0 || c.what != "" && (len(found) != 1 || !strings.Contains(found[c.what], c.says)) {
				t.Errorf("found %v, want %q with %q", found, c.what, c.says)
			}
		})
	}
	for former := range coredecl.FormerTools {
		decls := programDecls()
		now := declares(t, decls)
		if found := undone("0.4.1", declared{Tools: []string{former}}, now, decls, nil); len(found) > 0 {
			t.Errorf("the tool %s: %v", former, found)
		}
	}
}

func TestTheLinesOfWhatChangedOnPurposeAreThoseThatAreNeeded(t *testing.T) {
	t.Parallel()
	purpose, err := onPurpose("# why\n\nfield folders rows[].path: it is told by the event\nsetting a.b: nobody set it\n")
	if err != nil {
		t.Fatal(err)
	}
	missing, stale := notTold(map[string]string{"setting a.b": "it is gone", "tool whoami": "it is gone"}, purpose)
	if !slices.Equal(missing, []string{"tool whoami: it is gone"}) || !slices.Equal(stale, []string{"field folders rows[].path"}) {
		t.Errorf("missing %q, stale %q", missing, stale)
	}
	for _, text := range []string{"setting a.b", "setting a.b: ", "setting a.b: once\nsetting a.b: twice"} {
		if _, err := onPurpose(text); err == nil {
			t.Errorf("%q is taken", text)
		}
	}
}

// TestWriteWhatAReleaseDeclared writes declared.json for the release named in
// RELEASES_WRITE_DECLARED from the program it is run in, and a changed.txt without a
// line where there is none.
func TestWriteWhatAReleaseDeclared(t *testing.T) {
	version := os.Getenv(writeDeclaredEnv)
	if version == "" {
		t.Skip(writeDeclaredEnv + " names the release whose declared.json is written")
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(declares(t, programDecls())); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(releasesDir, version, "declared.json"), b.String())
	changed := filepath.Join(releasesDir, version, "changed.txt")
	if _, err := os.Stat(changed); err != nil {
		putFile(t, changed, "# What "+version+" declared and a later version did away with on purpose, one line each: what it is, as the test of the\n"+
			"# declarations names it, a colon, and why nothing carries it over.\n")
	}
}
