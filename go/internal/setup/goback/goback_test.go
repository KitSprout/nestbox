package goback

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

var made = time.Date(2027, 3, 2, 14, 10, 12, 0, time.UTC)

// release is what a release says of itself.
func release(version, minimum string, database, settings int) releases.Info {
	return releases.Info{Version: version, MinimumCompatible: minimum, Reads: map[string]int{"database": database, "settings": settings, "spool": 1}}
}

// host has these forms.
func host(database, settings, spool int) []Form {
	return []Form{{"database", database, true}, {"settings", settings, true}, {"spool", spool, false}}
}

// saved is a complete copy that by's data was saved in, made that many days after
// made.
func saved(days int, by string, database, settings int) Copy {
	at := made.AddDate(0, 0, days)
	name := switchlog.NewSet(at, by)
	return Copy{Name: name, List: &switchlog.List{ID: name, At: switchlog.At(at), Versions: switchlog.Versions{Nestbox: by},
		Formats: map[string]int{"database": database, "settings": settings}}}
}

// unread is a copy whose list cannot be read, and unfinished one without a list.
func unread(days int) Copy {
	return Copy{Name: switchlog.NewSet(made.AddDate(0, 0, days), "0.5.2"), Err: errors.New("manifest.json: permission denied")}
}
func unfinished(days int) Copy {
	return Copy{Name: switchlog.NewSet(made.AddDate(0, 0, days), "0.5.2")}
}

// Every pair of a form on the host and a number of the earlier version, for two
// formats at once: the data stays exactly where both are read, and else the copy
// goes in where the version reads both of its forms.
func TestTheDataGoesBackExactlyWhereAFormIsAboveTheNumber(t *testing.T) {
	const top = 3
	for n := range top * top * top * top * top * top {
		at := func(i int) int {
			v := n
			for range i {
				v /= top
			}
			return v%top + 1
		}
		db, set, readsDB, readsSet, copyDB, copySet := at(0), at(1), at(2), at(3), at(4), at(5)
		w, err := Find(In{From: "0.6.0", To: release("0.5.2", "0.5.0", readsDB, readsSet), Forms: host(db, set, 1),
			Copies: []Copy{saved(0, "0.5.2", copyDB, copySet)}})
		want := "stays"
		if db > readsDB || set > readsSet {
			want = "goes back"
			if copyDB > readsDB || copySet > readsSet {
				want = "refused"
			}
		}
		got := "stays"
		var no *RefusedError
		switch {
		case errors.As(err, &no) && no.Code == CodeDataTooNew && w == nil:
			got = "refused"
		case err != nil:
			got = err.Error()
		case w.Copy != nil:
			got = "goes back"
		}
		if got != want {
			t.Errorf("host %d %d, reads %d %d, copy %d %d: %s, want %s", db, set, readsDB, readsSet, copyDB, copySet, got, want)
		}
	}
}

func TestAFormatThatTheEarlierVersionDoesNotUseKeepsNothingFromIt(t *testing.T) {
	forms := append(host(2, 2, 1), Form{Name: "journal", Have: 4}, Form{Name: "notes", Have: 3, InCopy: true})
	w, err := Find(In{From: "0.6.0", To: release("0.5.2", "0.5.0", 2, 2), Forms: forms})
	if err != nil || w.Copy != nil {
		t.Errorf("%+v, %v", w, err)
	}
	c := saved(0, "0.5.2", 2, 2)
	c.List.Formats["notes"] = 3
	if w, err = Find(In{From: "0.6.0", To: release("0.5.2", "0.5.0", 2, 2), Forms: host(3, 2, 1), Copies: []Copy{c}}); err != nil || w.Copy == nil {
		t.Errorf("a copy that holds one: %+v, %v", w, err)
	}
}

func TestTheNewestCopyThatTheEarlierVersionReadsIsTaken(t *testing.T) {
	two := release("0.5.2", "0.5.0", 2, 2)
	for _, c := range []struct {
		name   string
		to     releases.Info
		copies []Copy
		want   string // the name of the copy; "" when refused
		code   string
		says   string // in the refusal
	}{
		{name: "none", to: two, code: CodeDataTooNew, says: "there is no saved copy of an earlier form"},
		{name: "one", to: two, copies: []Copy{saved(0, "0.5.2", 2, 2)}, want: saved(0, "0.5.2", 2, 2).Name},
		{name: "two that it reads, the older first", to: two, copies: []Copy{saved(0, "0.5.1", 2, 2), saved(5, "0.5.2", 2, 2)},
			want: saved(5, "0.5.2", 2, 2).Name},
		{name: "the newer is above its numbers", to: release("0.4.1", "0.4.0", 1, 1),
			copies: []Copy{saved(5, "0.5.2", 2, 2), saved(0, "0.4.1", 1, 1)}, want: saved(0, "0.4.1", 1, 1).Name},
		{name: "one form of the newer is above", to: two, copies: []Copy{saved(5, "0.5.9", 2, 3), saved(0, "0.5.2", 2, 2)},
			want: saved(0, "0.5.2", 2, 2).Name},
		{name: "both are above", to: release("0.4.1", "0.4.0", 1, 1), copies: []Copy{saved(5, "0.5.2", 2, 2), saved(0, "0.5.1", 2, 1)},
			code: CodeDataTooNew, says: "no saved copy fits it: that of 2027-03-07 14:10 is of nestbox 0.5.2, in a later form too; that of 2027-03-02 14:10 is of nestbox 0.5.1, in a later form too"},
		{name: "one of a version from which it is come to with its data as it is", to: release("0.5.2", "0.5.0", 3, 2),
			copies: []Copy{saved(0, "0.5.0", 2, 2)}, want: saved(0, "0.5.0", 2, 2).Name},
		{name: "one that it would have to convert", to: two, copies: []Copy{saved(0, "0.4.1", 1, 1)},
			code: CodeDataTooNew, says: "that of 2027-03-02 14:10 is of nestbox 0.4.1, in an earlier form, which would have to be converted (install 0.4.1 first, then update); nestbox 0.6.0 reads it"},
		{name: "one that says of no form what it is", to: two, copies: []Copy{{Name: "set-1", List: &switchlog.List{At: switchlog.At(made)}}},
			code: CodeDataTooNew, says: "does not say in which form its data is"},
		{name: "one that it would have to convert in one format", to: two, copies: []Copy{saved(0, "0.4.1", 2, 1)},
			code: CodeDataTooNew, says: "is of nestbox 0.4.1"},
		{name: "one of itself with a lower form", to: two, copies: []Copy{saved(0, "0.5.2", 1, 2)}, want: saved(0, "0.5.2", 1, 2).Name},
		{name: "one of an unknown version with a lower form", to: two, copies: []Copy{saved(0, "own", 1, 2)}, code: CodeDataTooNew, says: "of nestbox own, in an earlier form, which would have to be converted; nestbox 0.6.0"},
		{name: "one of an unknown version in its own forms", to: two, copies: []Copy{saved(0, "own", 2, 2)}, want: saved(0, "own", 2, 2).Name},
		{name: "unfinished", to: two, copies: []Copy{unfinished(0)}, code: CodeDataTooNew, says: "there is no saved copy"},
		{name: "an unfinished newer one", to: two, copies: []Copy{saved(0, "0.5.2", 2, 2), unfinished(5)}, want: saved(0, "0.5.2", 2, 2).Name},
		{name: "one that cannot be read", to: two, copies: []Copy{unread(0)}, code: CodeCheckFailed,
			says: "the list of one cannot be read: manifest.json: permission denied"},
		{name: "a newer one that cannot be read", to: two, copies: []Copy{saved(0, "0.5.2", 2, 2), unread(5)}, code: CodeCheckFailed, says: "permission denied"},
		{name: "an older one that cannot be read", to: two, copies: []Copy{unread(0), saved(5, "0.5.2", 2, 2)}, want: saved(5, "0.5.2", 2, 2).Name},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := slices.Clone(c.copies)
			w, err := Find(In{From: "0.6.0", To: c.to, Forms: host(3, 3, 1), Copies: c.copies, Zone: time.UTC})
			if c.want != "" {
				if err != nil || w.Copy == nil || w.Copy.Name != c.want {
					t.Errorf("%+v, %v; want %s", w, err, c.want)
				}
			} else {
				var no *RefusedError
				if !errors.As(err, &no) || no.Code != c.code || !slices.Equal(no.ReadBy, []string{"0.6.0"}) || !strings.Contains(no.Reason, c.says) || w != nil {
					t.Errorf("%+v, %+v; want %s: %s", w, err, c.code, c.says)
				}
			}
			if !reflect.DeepEqual(before, c.copies) {
				t.Error("the copies given were put in another order")
			}
		})
	}
	// A copy that cannot be read is no matter where the data stays.
	if w, err := Find(In{From: "0.6.0", To: two, Forms: host(2, 2, 1), Copies: []Copy{unread(0)}}); err != nil || w.Copy != nil {
		t.Errorf("%+v, %v", w, err)
	}
}

// What no copy holds stays in its later form, whatever is put back.
func TestAFormThatNoCopyHoldsKeepsTheHostFromGoingBack(t *testing.T) {
	for _, forms := range [][]Form{host(3, 2, 2), host(2, 2, 2)} {
		w, err := Find(In{From: "0.6.0", To: release("0.5.2", "0.5.0", 2, 2), Forms: forms, Copies: []Copy{saved(0, "0.5.2", 2, 2)}})
		var no *RefusedError
		if !errors.As(err, &no) || no.Code != CodeDataTooNew || w != nil || !strings.Contains(no.Reason, "(spool 2, it reads 1), and no saved copy holds that") {
			t.Errorf("%v: %+v, %v", forms, w, err)
		}
	}
}

func TestARefusalNamesTheVersionsThatReadTheData(t *testing.T) {
	for _, c := range []struct {
		name  string
		known []releases.Info
		want  []string
		says  string
	}{
		{name: "none is known", want: []string{"0.6.1"}, says: "; nestbox 0.6.1 reads it"},
		{name: "those down to the first that does not", want: []string{"0.5.3", "0.6.0", "0.6.1"}, says: "; nestbox 0.5.3 to 0.6.1 read it",
			known: []releases.Info{release("0.5.2", "0.5.0", 2, 2), release("0.6.0", "0.6.0", 3, 2), release("0.7.0", "0.7.0", 4, 2),
				release("0.6.1", "0.6.0", 3, 2), release("0.5.3", "0.5.0", 3, 2), release("0.5.1", "0.5.0", 3, 2)}},
	} {
		_, err := Find(In{From: "0.6.1", To: release("0.5.2", "0.5.0", 2, 2), Forms: host(3, 2, 1), Releases: c.known})
		var no *RefusedError
		if !errors.As(err, &no) || !slices.Equal(no.ReadBy, c.want) || !strings.HasSuffix(no.Reason, c.says) {
			t.Errorf("%s: %+v", c.name, err)
		}
	}
	_, err := Find(In{From: "0.6.0", To: release("0.4.1", "0.4.0", 1, 1), Forms: host(3, 2, 1)})
	want := "the stored data is in a later form than nestbox 0.4.1 reads (database 3, it reads 1; settings 2, it reads 1), " +
		"and there is no saved copy of an earlier form; nestbox 0.6.0 reads it"
	if err == nil || err.Error() != want {
		t.Errorf("got  %v\nwant %s", err, want)
	}
}

// wayBack is a way from 0.6.0 to a version that reads the database's form 2, on a
// host with the form 3 whose copy is of these versions.
func wayBack(t *testing.T, to string, then, now switchlog.Versions) *Way {
	t.Helper()
	c := saved(0, to, 2, 2)
	then.Nestbox = to
	c.List.Versions = then
	w, err := Find(In{From: "0.6.0", To: release(to, to, 2, 2), Forms: host(3, 2, 1), Copies: []Copy{c}, InUse: now, Zone: zone})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

var feeds = switchlog.Extension{Name: "feeds", Version: "1.4.0", Problems: []string{"needs interface 2"}}

// The times are of a zone that no host of the tests has.
var zone = time.FixedZone("", 5*3600+45*60)

func TestTheQuestionBeforeTheDataGoesBack(t *testing.T) {
	then := switchlog.Versions{ClaudeCode: "2.1.340", Extensions: map[string]string{"notes": "1.0.0", "feeds": "1.4.0"}}
	now := switchlog.Versions{ClaudeCode: "2.1.358", Extensions: map[string]string{"notes": "1.2.0", "feeds": "1.4.0"}}
	w := wayBack(t, "0.5.2", then, now)
	if !maps.Equal(w.Check, then.Extensions) {
		t.Errorf("the extensions are judged by %v", w.Check)
	}
	q, ok := w.Question(Asked{Resting: []switchlog.Extension{feeds}, Now: made.Add(71 * time.Hour)})
	const want = `nestbox 0.6.0 → 0.5.2

The data goes back to the copy of 2027-03-02 19:55. Written since then and lost:
  settings, messages, events and usage records of 3 days.
Claude Code goes back to 2.1.340, notes to 1.0.0; the extensions' own data stays as it is.
After that Claude Code may be updated again by itself, as update.claude says.
Extensions that do not run on 0.5.2 (kept, with their settings and data):
  feeds 1.4.0: needs interface 2

Go back to 0.5.2? [y/N] `
	if got := q.Says + "\n" + q.Asks; !ok || got != want {
		t.Errorf("%v\n%s\nwant\n%s", ok, got, want)
	}
}

func TestTheQuestionNamesOnlyWhatChanges(t *testing.T) {
	const back = "The data goes back to the copy of 2027-03-02 19:55. Written since then and lost:\n" +
		"  settings, messages, events and usage records of 2 hours.\n"
	const tools = "Nestbox's tools go from sessions opened by hand; turn them on again after the next update.\n"
	const rests = "Extensions that do not run on %s (kept, with their settings and data):\n  feeds 1.4.0: needs interface 2\n"
	ext := func(v ...string) map[string]string {
		m := map[string]string{}
		for i := 0; i < len(v); i += 2 {
			m[v[i]] = v[i+1]
		}
		return m
	}
	for _, c := range []struct {
		name      string
		to        string
		then, now switchlog.Versions
		asked     Asked
		want      string
	}{
		{name: "the data alone", to: "0.5.2", want: back},
		{name: "the same versions", to: "0.5.2", then: switchlog.Versions{ClaudeCode: "2.1.340", Extensions: ext("notes", "1.0.0")},
			now: switchlog.Versions{ClaudeCode: "2.1.340", Extensions: ext("notes", "1.0.0")}, want: back},
		{name: "Claude Code", to: "0.5.2", then: switchlog.Versions{ClaudeCode: "2.1.340"}, now: switchlog.Versions{ClaudeCode: "2.1.358"},
			want: back + "Claude Code goes back to 2.1.340.\nAfter that Claude Code may be updated again by itself, as update.claude says.\n"},
		{name: "a copy that names no Claude Code", to: "0.5.2", now: switchlog.Versions{ClaudeCode: "2.1.358"}, want: back},
		{name: "extensions, by name", to: "0.5.2", then: switchlog.Versions{Extensions: ext("notes", "1.0.0", "feeds", "1.3.0")},
			now: switchlog.Versions{Extensions: ext("notes", "1.2.0", "feeds", "1.4.0")}, want: back + "feeds goes back to 1.3.0, notes to 1.0.0; the extensions' own data stays as it is.\n"},
		{name: "back from a version it had gone back to", to: "0.5.2", then: switchlog.Versions{Extensions: ext("notes", "1.2.0")},
			now: switchlog.Versions{Extensions: ext("notes", "1.0.0")}, want: back + "notes goes back to 1.2.0; the extensions' own data stays as it is.\n"},
		{name: "one installed since", to: "0.5.2", now: switchlog.Versions{Extensions: ext("mail", "1.1.0")},
			want: back + "Installed since then and no longer there: mail 1.1.0.\n"},
		{name: "one removed since", to: "0.5.2", then: switchlog.Versions{Extensions: ext("jobs", "2.0.0")},
			want: back + "Removed since then and listed again, without its files: jobs 2.0.0.\n"},
		{name: "everything", to: "0.4.1", then: switchlog.Versions{Extensions: ext("jobs", "2.0.0", "ci", "1.0.0", "notes", "1.0.0")},
			now:   switchlog.Versions{Extensions: ext("notes", "1.2.0", "mail", "1.1.0", "cal", "3.0.0", "mine", "")},
			asked: Asked{ByHand: true, Resting: []switchlog.Extension{feeds}},
			want: back + "notes goes back to 1.0.0; the extensions' own data stays as it is.\n" + fmt.Sprintf(rests, "0.4.1") +
				"Installed since then and no longer there: cal 3.0.0, mail 1.1.0.\n" +
				"Removed since then and listed again, without their files: ci 1.0.0, jobs 2.0.0.\n" + tools},
		{name: "the tools are not in them", to: "0.4.1", want: back},
		{name: "the tools in sessions opened by hand", to: "0.4.1", asked: Asked{ByHand: true}, want: back + tools},
		{name: "a version that has the setting", to: "0.5.0", asked: Asked{ByHand: true}, want: back},
		{name: "extensions and the tools", to: "0.4.1", asked: Asked{ByHand: true, Resting: []switchlog.Extension{feeds}},
			want: back + fmt.Sprintf(rests, "0.4.1") + tools},
		{name: "several reasons over lines", to: "0.5.2", asked: Asked{Resting: []switchlog.Extension{{Name: "jobs", Problems: []string{"one\n two", "three"}}}},
			want: back + "Extensions that do not run on 0.5.2 (kept, with their settings and data):\n  jobs: one two; three\n"},
	} {
		w := wayBack(t, c.to, c.then, c.now)
		c.asked.Now = made.Add(2 * time.Hour)
		q, ok := w.Question(c.asked)
		if want := "nestbox 0.6.0 → " + c.to + "\n\n" + c.want; !ok || q.Says != want || q.Asks != "Go back to "+c.to+"? [y/N] " ||
			q.HandsOff != strings.Contains(c.want, tools) {
			t.Errorf("%s: %v, %q\n%s\nwant\n%s", c.name, ok, q.Asks, q.Says, want)
		}
	}
	// Where the data stays.
	for _, c := range []struct {
		name  string
		to    string
		asked Asked
		want  string // "" for no question
	}{
		{name: "nothing", to: "0.5.2"},
		{name: "nothing, in a version before the setting", to: "0.4.1"},
		{name: "a build of one's own", to: "0.0.0-dev", asked: Asked{ByHand: true}},
		{name: "the tools, in a version that has the setting", to: "0.5.2", asked: Asked{ByHand: true}},
		{name: "the tools", to: "0.4.1", asked: Asked{ByHand: true}, want: tools},
		{name: "an extension", to: "0.5.2", asked: Asked{Resting: []switchlog.Extension{feeds}}, want: fmt.Sprintf(rests, "0.5.2")},
		{name: "both", to: "0.4.1", asked: Asked{ByHand: true, Resting: []switchlog.Extension{feeds}}, want: fmt.Sprintf(rests, "0.4.1") + tools},
	} {
		w, err := Find(In{From: "0.6.0", To: release(c.to, "0.4.0", 3, 2), Forms: host(3, 2, 1), Copies: []Copy{saved(0, "0.5.2", 2, 2)}, InUse: switchlog.Versions{Extensions: ext("feeds", "1.4.0")}})
		if err != nil {
			t.Fatal(err)
		}
		q, ok := w.Question(c.asked)
		if !maps.Equal(w.Check, ext("feeds", "1.4.0")) {
			t.Errorf("%s: the extensions are judged by %v", c.name, w.Check)
		}
		if q.HandsOff != strings.Contains(c.want, tools) || ok != (c.want != "") || ok && q.Says != "nestbox 0.6.0 → "+c.to+"\n\n"+c.want {
			t.Errorf("%s: %v\n%s", c.name, ok, q.Says)
		}
	}
}

// Extensions installed or removed since the copy was made are told apart, and the
// earlier version is asked about none of them. One in a folder of the user's, which
// no copy names, it is asked about.
func TestExtensionsInstalledOrRemovedSinceTheCopy(t *testing.T) {
	w := wayBack(t, "0.5.2", switchlog.Versions{Extensions: map[string]string{"notes": "1.0.0", "jobs": "2.0.0"}},
		switchlog.Versions{Extensions: map[string]string{"notes": "1.0.0", "feeds": "1.4.0", "mine": ""}})
	if !reflect.DeepEqual(w.Added, []Moved{{Name: "feeds", From: "1.4.0"}}) || !reflect.DeepEqual(w.Removed, []Moved{{Name: "jobs", To: "2.0.0"}}) ||
		len(w.Extensions) != 0 || !maps.Equal(w.Check, map[string]string{"notes": "1.0.0", "mine": ""}) {
		t.Errorf("%+v", w)
	}
	w = wayBack(t, "0.5.2", switchlog.Versions{}, switchlog.Versions{Extensions: map[string]string{"mine": ""}})
	if len(w.Added) != 0 || !maps.Equal(w.Check, map[string]string{"mine": ""}) {
		t.Errorf("a copy that names none: %+v", w)
	}
}

func TestTheLossIsNeverSaidShorterThanItIs(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Hour: "", 0: " of 1 minute", time.Minute: " of 1 minute", 61 * time.Second: " of 2 minutes", time.Hour: " of 60 minutes",
		time.Hour + time.Second: " of 2 hours", 24 * time.Hour: " of 24 hours", 25 * time.Hour: " of 2 days", 72 * time.Hour: " of 3 days", 73 * time.Hour: " of 4 days",
	} {
		if got := span(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

// A copy that names no extension is no reason to check those installed since.
func TestACopyWithoutExtensionsHasNoneChecked(t *testing.T) {
	t.Parallel()
	in := In{From: "0.6.0", To: release("0.5.0", "0.5.0", 2, 2), Forms: host(3, 2, 1), Copies: []Copy{saved(0, "0.5.0", 2, 2)},
		InUse: switchlog.Versions{Extensions: map[string]string{"mail": "1.1.0"}}, Zone: time.UTC}
	w, err := Find(in)
	if err != nil || w.Check == nil || len(w.Check) != 0 || len(w.Added) != 1 {
		t.Errorf("%+v, %v", w, err)
	}
}
