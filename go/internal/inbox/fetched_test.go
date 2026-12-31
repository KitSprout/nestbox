package inbox_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/stored"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// looker is an extension that looks for messages at set times: its program prints what the
// file out has, says what err has and ends with the code in code, after it noted since when
// it was to look.
type looker struct {
	*contract
	every  string // as the manifest has it
	chosen manifest.FetchChoice
}

const looking = "extensions.extensions.fetch" // the worker that runs the program

// fetcher is a world with the module of the extensions itself.
func fetcher(t *testing.T, o opt) *world {
	t.Helper()
	o.hostClock = true
	return newWorldWith(t, o, coretest.Extensions())
}

func (w *world) looker(name string, every time.Duration) *looker {
	w.t.Helper()
	x := &looker{contract: &contract{w: w, name: name, dir: w.t.TempDir(), send: "mails", folders: []string{"notes"}}, every: "30m",
		chosen: manifest.FetchChoice{On: true, Every: every}}
	x.prints()
	x.manifest("")
	x.keeps()
	x.goesOn()
	x.w.changed(x.name)
	return x
}

// goesOn has the runs of the looker go on as if they had been turned on before now, and the
// first one was over: the next comes at its time.
func (x *looker) goesOn() {
	x.w.t.Helper()
	now := x.w.h.Clock.Now()
	if err := coretest.ChangeExtension(x.w.c.Layout(), x.name, func(r *extform.Row) {
		if r.Fetched.Due.IsZero() {
			r.Fetched.Due, r.Fetched.Every = now, x.chosen.EveryText()
		}
	}); err != nil {
		x.w.t.Fatal(err)
	}
}

func (x *looker) manifest(more string) {
	x.w.t.Helper()
	x.rest = `, "fetch": {"timing": {"every": "` + x.every + `"` + more + `}, "run": ["sh", "./look.sh"], "timeout": "20s"}`
	x.contract.manifest()
	write(x.w.t, filepath.Join(x.dir, "look.sh"), `cd "$NESTBOX_EXT_DIR" && echo "${NESTBOX_EXT_SINCE:-never}" >> runs
cat out; cat err >&2; exit $(cat code)
`)
}

// taken is that the user chose it so, by an add or a set.
func (x *looker) taken() {
	x.w.t.Helper()
	x.manifest("")
	x.saved()
}

func (x *looker) saved() {
	x.w.t.Helper()
	x.keeps()
	x.w.changed(x.name)
}

func (x *looker) keeps() {
	x.w.t.Helper()
	lay := x.w.c.Layout()
	hash, err := coretest.IssueCredential(lay, x.name)
	if err != nil {
		x.w.t.Fatal(err)
	}
	c := x.chosen
	if err := coretest.SaveExtension(lay, x.name, extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: x.dir}, Fetch: &c,
		Messages: &extform.Sending{Credential: hash, Folders: x.folders, Handling: extform.HandlingData}}); err != nil {
		x.w.t.Fatal(err)
	}
}

// ends has the program end so from now on.
func (x *looker) ends(code int, says string) {
	x.w.t.Helper()
	write(x.w.t, filepath.Join(x.dir, "code"), fmt.Sprint(code))
	write(x.w.t, filepath.Join(x.dir, "err"), says)
}

// prints has it end well and print the lines from now on.
func (x *looker) prints(lines ...string) {
	x.w.t.Helper()
	x.ends(0, "")
	write(x.w.t, filepath.Join(x.dir, "out"), strings.Join(append(lines, ""), "\n"))
}

func mail(n int) string {
	return fmt.Sprintf(`{"protocol": 2, "type": "send", "id": "r-%d", "text": "mail %d", "to": "notes", "source_msg_id": "m-%d"}`, n, n, n)
}

func mails(from, to int) (out []string) {
	for n := from; n <= to; n++ {
		out = append(out, mail(n))
	}
	return out
}

// sinces are the times that its runs were to look from, one of each.
func (x *looker) sinces() []string {
	b, _ := os.ReadFile(filepath.Join(x.dir, "runs"))
	return strings.Fields(string(b))
}

func (x *looker) wantRuns(n int, when string) {
	x.w.t.Helper()
	if got := x.sinces(); len(got) != n {
		x.w.t.Fatalf("%s it ran %d times, want %d: %q", when, len(got), n, got)
	}
}

// stands is the extension in the list.
func (x *looker) stands() extform.Listed {
	x.w.t.Helper()
	var l extform.Listing
	x.w.h.Decode(x.w.h.Call(coretest.Terminal(), true, extform.OpList, extform.ListArgs{Extension: x.name}), &l)
	if len(l.Rows) != 1 {
		x.w.t.Fatalf("%s is not listed", x.name)
	}
	return l.Rows[0]
}

func (x *looker) wantReason(want, when string) {
	x.w.t.Helper()
	e := x.stands()
	if (e.State == "problem") != (want != "") || !strings.Contains(e.Reason, want) {
		x.w.t.Errorf("%s: %s %q, want %q", when, e.State, e.Reason, want)
	}
}

// found are the texts of the messages in the inbox, each as often as it is there.
func (w *world) found() (out []string) {
	w.t.Helper()
	if err := w.c.Tx(func(tx *store.Tx) error {
		list, err := stored.Query(tx, "1 = 1")
		for _, r := range list {
			out = append(out, r.Body)
		}
		return err
	}); err != nil {
		w.t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func (w *world) wantFound(want []string, when string) {
	w.t.Helper()
	slices.Sort(want)
	if got := w.found(); !slices.Equal(got, want) {
		w.t.Errorf("%s: %d messages %q, want %d", when, len(got), got, len(want))
	}
}

func texts(from, to int) (out []string) {
	for n := from; n <= to; n++ {
		out = append(out, fmt.Sprint("mail ", n))
	}
	return out
}

// till moves the clock to a time of the first day.
func (w *world) till(clock string) {
	w.t.Helper()
	at, err := time.Parse(time.DateTime, "2026-12-01 "+clock)
	if err != nil {
		w.t.Fatal(err)
	}
	w.h.AdvanceTo(at)
}

func stamp(clock string) string { return "2026-12-01T" + clock + "Z" }

// It is run at the multiples of its interval, told since when, and a message that it finds
// twice comes in once. What was missed in a sleep is one run. A run that fails writes
// nothing, is told of until one is taken, and the next looks for the same.
func TestAnExtensionLooksForMessagesAtSetTimes(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true})
	w.open("aaaa", "notes", "1")
	x := w.looker("feeds", 30*time.Minute) // at 09:00
	x.prints(mail(1))
	w.till("09:29:59")
	x.wantRuns(0, "before its time")
	if e := x.stands(); e.State != "ok" || e.Fetch == nil || e.Fetch.LastAt != nil || e.Fetch.NextAt == nil || !e.Fetch.NextAt.Equal(coretest.Start.Add(30*time.Minute)) ||
		e.Choices.Fetch == nil || !e.Choices.Fetch.On || e.Choices.Fetch.Timing.Every != "30m" {
		t.Fatalf("listed as %s %q, %+v", e.State, e.Reason, e.Fetch)
	}
	w.till("09:30:00")
	x.prints(mail(1), mail(2))
	w.till("10:00:00")
	w.wantFound(texts(1, 2), "after two runs")
	if e := x.stands(); e.State != "ok" || e.Fetch.LastAt == nil || !e.Fetch.LastAt.Equal(coretest.Start.Add(time.Hour)) || e.Fetch.Reason != "" {
		t.Errorf("taken: %s %+v", e.State, e.Fetch)
	}
	for _, r := range w.list(inbox.ListArgs{}).Messages {
		if r.Next != nil || r.From != "extension:feeds" {
			t.Errorf("it goes on by %+v, from %s", r.Next, r.From)
		}
	}
	w.wantLines(0, "nobody chose that it comes in by itself")

	w.h.Clock.Sleep(100 * time.Minute) // over 10:30, 11:00 and 11:30
	w.h.Advance(time.Minute)
	x.wantRuns(3, "after a sleep over three of its times")
	x.prints(mail(3))
	x.ends(1, "error: no such host\nmore")
	w.till("12:00:00")
	w.wantFound(texts(1, 2), "after a run that failed")
	x.wantReason("looking for messages failed: no such host; it looks again at ", "after a run that failed")
	w.till("12:29:59")
	x.wantRuns(4, "no sooner for the failure")
	x.prints(mail(3))
	w.till("12:30:00")
	w.wantFound(texts(1, 3), "after the next")
	x.wantReason("", "after one that works")
	got := x.sinces()
	if want := []string{"never", stamp("09:30:00"), stamp("10:00:00"), got[3], got[3]}; !slices.Equal(got, want) || got[3] < stamp("11:40:00") || got[3] > stamp("11:42:00") {
		t.Errorf("it looked since %q", got)
	}
}

// Turned on, by an add or later, it looks at once, so that the user sees whether it works, and
// then at the times of its interval. Where it cannot look yet the first run waits, and an
// interval that is changed meanwhile takes nothing of it away.
func TestTheFirstRunComesAtOnce(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true})
	w.till("13:07:00")
	x := &looker{contract: &contract{w: w, name: "feeds", dir: t.TempDir(), send: "mails", folders: []string{"notes"}}, every: "30m",
		chosen: manifest.FetchChoice{On: true, Every: 30 * time.Minute}}
	x.prints(mail(1))
	x.taken()
	x.wantRuns(1, "added")
	w.wantFound(texts(1, 1), "added")
	if e := x.stands(); e.State != "ok" || e.Fetch.LastAt == nil || !e.Fetch.NextAt.Equal(time.Date(2026, 12, 1, 13, 30, 0, 0, time.UTC)) {
		t.Errorf("listed as %s %q, %+v", e.State, e.Reason, e.Fetch)
	}
	w.till("13:29:59")
	x.wantRuns(1, "before its time")
	w.till("13:30:00")
	x.wantRuns(2, "at its time")
	w.restart()
	w.changed(x.name)
	x.wantRuns(2, "nestbox started anew, and the extension set")

	x.chosen.On = false
	x.saved()
	if err := os.Rename(filepath.Join(x.dir, "look.sh"), filepath.Join(x.dir, "away")); err != nil {
		t.Fatal(err)
	}
	x.chosen.On = true
	x.saved()
	x.chosen.Every = 15 * time.Minute
	x.saved()
	x.wantRuns(2, "turned on without its program")
	if e := x.stands(); e.Fetch.NextAt != nil {
		t.Errorf("without its program: %+v", e.Fetch)
	}
	w.restart()
	if err := os.Rename(filepath.Join(x.dir, "away"), filepath.Join(x.dir, "look.sh")); err != nil {
		t.Fatal(err)
	}
	w.h.Advance(6 * time.Minute)
	x.wantRuns(3, "once its program is there")
	w.till("13:44:59")
	x.wantRuns(3, "before the next")
}

// More than the rate allows waits and is not refused; what a stop of nestbox cut off is
// looked for again, and each message is there once.
func TestWhatIsFoundIsWrittenAtTheRateAndLostByNoStop(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, settings: "[messaging]\nrate_per_minute = 60\n"})
	x := w.looker("feeds", 30*time.Minute)
	x.prints(mails(1, 90)...)
	w.till("09:30:00")
	w.wantFound(texts(1, 60), "at once")
	w.till("09:30:59")
	w.wantFound(texts(1, 60), "within the minute")
	if e := x.stands(); e.Fetch.LastAt != nil || e.State != "ok" {
		t.Errorf("taken before all was written: %+v", e.Fetch)
	}
	w.till("09:31:00")
	w.wantFound(texts(1, 90), "after a minute")
	if n := len(w.rejected()); n != 0 {
		t.Errorf("%d refused", n)
	}
	x.prints(mails(91, 180)...)
	w.till("10:00:30")
	w.wantFound(texts(1, 150), "of the second run")
	w.restart()
	x.wantReason("nestbox ended before it was done", "cut off")
	x.wantRuns(2, "started anew") // the next one comes as if nothing had failed
	w.till("10:31:00")
	w.wantFound(texts(1, 180), "after the run that follows")
	x.wantReason("", "after the run that follows")
	if got, want := x.sinces(), []string{"never", stamp("09:30:00"), stamp("09:30:00")}; !slices.Equal(got, want) {
		t.Errorf("it looked since %q, want %q", got, want)
	}
	w.till("11:00:00")
	if got := x.sinces(); got[len(got)-1] != stamp("10:30:00") {
		t.Errorf("then since %q", got)
	}
}

// Wherever nestbox ends within a run, the next one looks for the same.
func TestARunIsTakenOnlyOnceAllIsWrittenAndNoted(t *testing.T) {
	t.Parallel()
	for when, cut := range map[string]func(w *world, x *looker){
		"before its program began": func(w *world, x *looker) { w.till("09:30:30") }, // its worker takes a minute
		"when all was written and that was not noted": func(w *world, x *looker) {
			w.till("09:35:00")
			w.wantFound(texts(1, 3), "written")
			if err := coretest.ChangeExtension(w.c.Layout(), x.name, func(r *extform.Row) {
				r.Fetched.Since, r.Fetched.Taken, r.Fetched.Began = time.Time{}, time.Time{}, coretest.Start.Add(30*time.Minute)
			}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		w := fetcher(t, opt{keep: true, works: map[string]time.Duration{looking: time.Minute}})
		x := w.looker("feeds", 30*time.Minute)
		x.prints(mails(1, 3)...)
		cut(w, x)
		w.restart()
		x.wantReason("nestbox ended before", when)
		w.till("10:05:00")
		w.wantFound(texts(1, 3), when)
		x.wantReason("", when)
		if got := x.sinces(); got[len(got)-1] != "never" {
			t.Errorf("%s: it looked since %q", when, got)
		}
	}
}

// A full inbox leaves the run not taken; what does not fit comes in once there is room.
func TestAFullInboxInTheMiddleOfARunLosesNothing(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, settings: "[inbox]\ncapacity = 10\n"})
	x := w.looker("feeds", 30*time.Minute)
	x.prints(mails(1, 15)...)
	w.till("09:30:00")
	w.wantFound(texts(1, 10), "with a full inbox")
	x.wantReason("looking for messages failed: not all that it found was written: the inbox is full (inbox.capacity); it looks again at ", "with a full inbox")
	if n := len(w.rejected()); n != 1 {
		t.Errorf("%d refusals recorded, want that of the first alone", n)
	}
	for _, r := range w.list(inbox.ListArgs{}).Messages {
		w.h.Call(coretest.Terminal(), true, inbox.OpMark, inbox.MarkArgs{ID: r.ID, State: inbox.StateRead})
	}
	w.till("10:00:00")
	x.wantReason("", "with room again")
	unread := 0
	for _, r := range w.list(inbox.ListArgs{}).Messages {
		unread++
		if n := 0; func() bool { fmt.Sscanf(r.Text, "mail %d", &n); return n <= 10 }() {
			t.Errorf("%s came in twice", r.Text)
		}
	}
	if unread != 5 || !slices.Equal(x.sinces(), []string{"never", "never"}) {
		t.Errorf("%d came in then; it looked since %q", unread, x.sinces())
	}
}

// What a full inbox clears to make room is not written once more by the runs that follow, nor
// is what the user deleted: each message comes in once, and all of them do.
func TestMoreThanTheInboxHoldsComesInOnceAsRoomIsMade(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, settings: "[inbox]\ncapacity = 10\n"})
	x := w.looker("feeds", 30*time.Minute)
	x.prints(mails(1, 25)...)
	var came []string
	for _, at := range []string{"09:30:00", "10:00:00", "10:30:00"} {
		w.till(at)
		for _, r := range w.list(inbox.ListArgs{}).Messages {
			came = append(came, r.Text)
			w.mark(r.ID, inbox.StateRead)
		}
		w.restart()
	}
	slices.Sort(came)
	want := texts(1, 25)
	if slices.Sort(want); !slices.Equal(came, want) {
		t.Errorf("%d came in: %q", len(came), came)
	}
	x.wantReason("", "once all are in")
	if n := 0; w.c.Tx(func(tx *store.Tx) error { return tx.QueryRow(`SELECT count(*) FROM extensions_found`).Scan(&n) }) != nil || n != 0 {
		t.Errorf("%d are still noted", n)
	}
}

// Whatever its program prints, what is a message is written once and the rest is told of,
// by its place or its own id; nothing holds up what follows.
func TestWhatIsNoMessageIsToldOfAndHoldsUpNothing(t *testing.T) {
	t.Parallel()
	const head = `{"protocol": 2, "type": "send", "id": "r-0", "text": "x"`
	long := func(n int) string { return strings.Repeat("a", n) }
	for what, c := range map[string]struct {
		line, says string
	}{
		"text":                      {"Looking for mails...", "message 2: the line is not one JSON object"},
		"half a line":               {head, "message 2: the line is not one JSON object: it ends in the middle"},
		"no own id":                 {head + `}`, "message 2: source_msg_id is missing"},
		"another request":           {`{"protocol": 2, "type": "targets", "id": "r-0", "scheme": "person", "targets": []}`, "message 2: it is of the type targets"},
		"nestbox's own":             {`{"protocol": 2, "type": "stopping", "id": "r-0"}`, "message 2: "},
		"another number":            {`{"protocol": 3, "type": "send", "id": "r-0", "text": "x", "source_msg_id": "o"}`, "message 2: protocol is 3"},
		"another extension's from":  {head + `, "source_msg_id": "o-1", "from": "person:kim"}`, "o-1: feeds is no inbox extension"},
		"a folder not chosen":       {head + `, "source_msg_id": "o-2", "to": "web"}`, "o-2: feeds may not write to web"},
		"a line over the limit":     {head + `, "source_msg_id": "o-3", "title": "` + long(1<<20) + `"}`, "message 2: the line is longer than 1048576 bytes"},
		"a text over the limit":     {`{"protocol": 2, "type": "send", "id": "r-0", "source_msg_id": "o-4", "text": "` + long(900<<10) + `"}`, "o-4: "},
		"an own id of many lines":   {head + `, "source_msg_id": "a\nb"}`, "a: source_msg_id is one line"},
		"an answer to nobody's":     {head + `, "source_msg_id": "o-5", "reply_to": "msg-1"}`, "o-5: no message msg-1 is for feeds"},
		"an end that has passed":    {head + `, "source_msg_id": "o-6", "expires_at": "2026-11-30T09:00:00Z"}`, "o-6: expires_at has passed"},
		"nothing but the same":      {mail(1), ""},
		"an empty line and a space": {"\n  ", ""},
	} {
		w := fetcher(t, opt{keep: true})
		x := w.looker("feeds", 30*time.Minute)
		x.prints(mail(1), c.line, mail(2), mail(1))
		w.till("09:30:00")
		w.wantFound(texts(1, 2), what)
		if c.says == "" {
			x.wantReason("", what)
			continue
		}
		x.wantReason("a message that it found was refused: "+c.says, what)
		e := x.stands()
		if e.Fetch.LastAt == nil || len(e.Reason) > 400 || strings.ContainsAny(e.Reason, "\n\r") || !strings.HasPrefix(e.Fetch.Reason, "refused: ") {
			t.Errorf("%s: %+v, %q", what, e.Fetch, e.Reason)
		}
		x.prints(mail(3))
		w.till("10:00:00")
		x.wantReason("", what+", then nothing wrong")
		if got := x.sinces(); got[1] != stamp("09:30:00") {
			t.Errorf("%s: then it looked since %s", what, got[1])
		}
	}
}

func TestTheLastLineNeedsNoEndAndSeveralRefusedAreCounted(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true})
	x := w.looker("feeds", 30*time.Minute)
	x.prints()
	write(t, filepath.Join(x.dir, "out"), "a\nb\n"+mail(1)+"\nc\n"+mail(2))
	w.till("09:30:00")
	w.wantFound(texts(1, 2), "without an end of the last line")
	x.wantReason("message 1: the line is not one JSON object (and 2 more)", "three lines that are none")
}

// With another end than 0 nothing of what it printed is written, and why is told.
func TestARunThatDoesNotEndWellWritesNothing(t *testing.T) {
	t.Parallel()
	for script, says := range map[string]string{
		"cat out; exit 7":                          "its program failed and gave no reason",
		"cat out; echo signed out >&2; exit 6":     "signed out",
		"cat out; kill -9 $$":                      "its program failed and gave no reason",
		"cat out; yes | head -c 34000000":          "it printed more than 32 MB",
		`cat out; printf 'a\033[31mb' >&2; exit 1`: "a [31mb",
	} {
		w := fetcher(t, opt{keep: true})
		x := w.looker("feeds", 30*time.Minute)
		x.prints(mail(1))
		write(t, filepath.Join(x.dir, "look.sh"), `cd "$NESTBOX_EXT_DIR"; `+script)
		w.till("09:30:00")
		w.wantFound(nil, script)
		x.wantReason("looking for messages failed: "+says+"; it looks again at ", script)
	}
}

// A hundred messages at once hold up neither the loop nor another extension's.
func TestManyMessagesOfOneExtensionHoldUpNoOther(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, settings: "[messaging]\nrate_per_minute = 20\n"})
	x, y := w.looker("feeds", 30*time.Minute), w.looker("mails", 30*time.Minute)
	x.prints(mails(1, 100)...)
	y.prints(mails(101, 105)...)
	w.till("09:30:00")
	w.wantFound(append(texts(1, 20), texts(101, 105)...), "at once")
	w.till("09:34:00")
	w.wantFound(texts(1, 105), "after 4 minutes")
	// What it finds again needs no room at the rate.
	again := strings.ReplaceAll(strings.Join(mails(1, 100), "\n"), `"id": "r-`, `"id": "q-`) // by other requests
	x.prints(again, mail(106))
	w.till("10:00:00")
	w.wantFound(texts(1, 106), "found again")
	x.wantReason("", "found again")
}

// One run at a time: what falls due meanwhile is one run after it.
func TestARunLongerThanItsIntervalIsFollowedByOne(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, works: map[string]time.Duration{looking: 12 * time.Minute}})
	x := w.looker("feeds", 5*time.Minute)
	x.every = "5m"
	x.taken()
	w.till("09:16:59")
	x.wantRuns(0, "while the first is on")
	w.till("09:17:00") // begun at 09:05
	x.wantRuns(1, "after the first")
	w.till("09:28:59")
	x.wantRuns(1, "while the second is on")
	w.till("09:29:00")
	if got, want := x.sinces(), []string{"never", stamp("09:05:00")}; !slices.Equal(got, want) {
		t.Errorf("it looked since %q, want %q", got, want)
	}
}

// A clock that ran far ahead and is put right hides nothing, also where nestbox was started
// anew meanwhile and cannot say by how much: it looks from a week before then.
func TestAClockPutRightLosesNoMessages(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true})
	x := w.looker("feeds", 30*time.Minute)
	w.till("09:30:00")
	w.h.Clock.Sleep(400 * 24 * time.Hour) // set ahead by mistake
	w.h.Advance(time.Minute)
	x.wantRuns(2, "with the clock ahead, once")
	w.h.Clock.SetBack(400 * 24 * time.Hour)
	w.restart()
	w.h.Advance(28 * time.Minute)
	x.wantRuns(2, "put right, it finds nothing due")
	w.h.Advance(2 * time.Minute)
	got := x.sinces()
	if len(got) != 3 || !strings.HasPrefix(got[2], "2026-11-24T") {
		t.Fatalf("it looked since %q", got)
	}
	w.h.Advance(30 * time.Minute)
	if got = x.sinces(); len(got) != 4 || !strings.HasPrefix(got[3], "2026-12-01T") {
		t.Errorf("then since %q", got)
	}
}

// Put right by less than its interval, or while a run is on, the clock hides nothing either.
func TestAClockPutBackALittleLosesNoMessages(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, works: map[string]time.Duration{looking: 10 * time.Minute}})
	x := w.looker("feeds", 30*time.Minute) // the clock is 10 minutes ahead
	w.till("09:45:00")
	w.h.Clock.SetBack(10 * time.Minute) // 09:35, and its run began at 09:20
	w.till("10:35:00")                  // the run of 10:30 is on
	w.h.Clock.SetBack(15 * time.Minute) // 10:20, and it began at 10:15
	w.till("10:45:00")
	if got, want := x.sinces(), []string{"never", stamp("09:20:00"), stamp("10:00:00"), stamp("10:15:00")}; !slices.Equal(got, want) {
		t.Errorf("it looked since %q, want %q", got, want)
	}
}

// A changed interval counts from the change on, also while a run is on, which goes on.
func TestAChangedIntervalCountsFromTheChange(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, works: map[string]time.Duration{looking: 10 * time.Minute}})
	x := w.looker("feeds", 30*time.Minute)
	x.prints(mail(1))
	w.till("09:35:00") // the run of 09:30 is on
	x.chosen.Every = 7 * time.Minute
	x.taken()
	w.till("09:40:00")
	w.wantFound(texts(1, 1), "the run that was on")
	w.till("09:51:59") // due at 09:42, and its worker takes ten minutes
	x.wantRuns(1, "before the changed interval is over")
	w.till("09:52:00")
	x.wantRuns(2, "after it")
	if got := x.sinces()[1]; got != stamp("09:30:00") {
		t.Errorf("since %s", got)
	}
}

// Turned off, or removed, in the middle: nothing more is written, and turned on again it
// looks at once, from where it was.
func TestTurnedOffInTheMiddleNothingMoreIsWritten(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, settings: "[messaging]\nrate_per_minute = 5\n"})
	x := w.looker("feeds", 30*time.Minute)
	w.till("09:30:00") // taken, with nothing found
	x.prints(mails(1, 12)...)
	w.till("10:00:00")
	w.wantFound(texts(1, 5), "in the middle")
	x.chosen.On = false
	x.saved()
	w.till("11:10:00")
	w.wantFound(texts(1, 5), "turned off")
	if e := x.stands(); e.State != "ok" || e.Choices.Fetch.On || e.Fetch.NextAt != nil {
		t.Errorf("turned off: %s %q %+v", e.State, e.Reason, e.Fetch)
	}
	x.wantRuns(2, "turned off")
	x.chosen.On = true
	x.saved()
	x.wantRuns(3, "turned on again")
	w.till("11:10:30")
	w.wantFound(texts(1, 10), "turned on again")
	if got := x.sinces()[2]; got != stamp("09:30:00") {
		t.Errorf("it looked since %s", got)
	}
	if err := coretest.RemoveExtension(w.c.Layout(), x.name); err != nil {
		t.Fatal(err)
	}
	w.changed(x.name)
	w.till("13:00:00")
	w.wantFound(texts(1, 10), "removed")
	x.wantRuns(3, "removed")
	x.saved() // added again: another one of the name, which has looked for nothing yet
	if got := x.sinces(); got[len(got)-1] != "never" {
		t.Errorf("added again it looked since %q", got)
	}
}

// Removed or turned off while its program runs: what that prints does not count.
func TestWhatARunFindsForNobodyDoesNotCount(t *testing.T) {
	t.Parallel()
	for what, change := range map[string]func(w *world, x *looker){
		"removed": func(w *world, x *looker) {
			if err := coretest.RemoveExtension(w.c.Layout(), x.name); err != nil {
				t.Fatal(err)
			}
			w.changed(x.name)
		},
		"turned off": func(w *world, x *looker) { x.chosen.On = false; x.saved() },
	} {
		w := fetcher(t, opt{keep: true, works: map[string]time.Duration{looking: 10 * time.Minute}})
		x := w.looker("feeds", 30*time.Minute)
		x.prints(mail(1))
		w.till("09:35:00")
		change(w, x)
		w.till("09:36:00")
		x.chosen.On = true
		x.saved()
		w.till("09:41:00")
		w.wantFound(nil, what)
		w.till("10:11:00")
		w.wantFound(texts(1, 1), what+", and on again")
	}
}

// One that cannot be run now misses nothing: its run takes place once it can, and what its
// state says is what holds it up.
func TestARunWaitsWhileTheExtensionCannotBeRun(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true})
	x := w.looker("feeds", 30*time.Minute)
	x.prints(mail(1))
	if err := os.Remove(filepath.Join(x.dir, "look.sh")); err != nil {
		t.Fatal(err)
	}
	w.till("09:32:00")
	x.wantReason("look.sh", "without its program")
	if e := x.stands(); e.Fetch.Reason != "" {
		t.Errorf("counted as a run: %+v", e.Fetch)
	}
	x.manifest("") // written again, and nobody tells nestbox
	w.till("09:40:00")
	x.wantRuns(1, "once it is there")
	write(t, filepath.Join(x.dir, manifest.File), "{")
	w.till("10:03:00")
	x.wantRuns(1, "with a manifest that does not read")
	x.taken()
	x.wantRuns(2, "as soon as it reads")
	w.wantFound(texts(1, 1), "at the end")
	x.wantReason("", "at the end")
}

// While what was found is written the extension may rest: nothing of it is refused then.
func TestAnExtensionThatRestsMeanwhileLosesNothing(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, settings: "[messaging]\nrate_per_minute = 5\n"})
	x := w.looker("feeds", 30*time.Minute)
	x.prints(mails(1, 12)...)
	w.till("09:30:30")
	x.contract.rest = `, "zebra": 1`
	x.contract.manifest()
	w.changed(x.name)
	w.till("09:32:00")
	w.wantFound(texts(1, 5), "while it rests")
	if n := len(w.rejected()); n != 0 {
		t.Errorf("%d refused", n)
	}
	x.taken()
	x.wantReason("looking for messages failed: not all that it found was written: feeds cannot be used now", "until the next run")
	w.till("10:03:00")
	w.wantFound(texts(1, 12), "once it does not")
	if got := x.sinces(); !slices.Equal(got, []string{"never", "never"}) {
		t.Errorf("it looked since %q", got)
	}
}

// Where the manifest says so a run that was missed is left out.
func TestARunMissedIsLeftOutWhereTheManifestSaysSo(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true})
	x := w.looker("feeds", 30*time.Minute)
	x.manifest(`, "catch_up": false`)
	x.saved()
	w.h.Clock.Sleep(100 * time.Minute)
	w.h.Advance(2 * time.Minute) // 10:42
	x.wantRuns(0, "after a sleep")
	w.till("11:00:00")
	x.wantRuns(1, "at its next time")
}

// At most four programs run at once, however many extensions look at the same moment.
func TestTheProgramsOfManyExtensionsRunAFewAtATime(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true, works: map[string]time.Duration{looking: time.Minute}})
	var all []*looker
	for i := range 6 {
		all = append(all, w.looker(fmt.Sprint("feeds-", i), 30*time.Minute))
	}
	ran := func() (n int) {
		for _, x := range all {
			n += len(x.sinces())
		}
		return n
	}
	w.till("09:31:00")
	if n := ran(); n != 4 {
		t.Errorf("%d ran at first", n)
	}
	w.till("09:32:00")
	if n := ran(); n != 6 {
		t.Errorf("%d ran in all", n)
	}
}

// Its program gets what a program for an item gets, and since when; no input.
func TestALookGetsTheEnvironmentOfAProgramForAnItem(t *testing.T) {
	t.Parallel()
	w := fetcher(t, opt{keep: true})
	x := w.looker("feeds", 30*time.Minute)
	write(t, filepath.Join(x.dir, "look.sh"), `cd "$NESTBOX_EXT_DIR"; { env | grep '^NESTBOX\|^PATH' | sort; echo "input $(cat | wc -c | tr -d ' ')"; echo "in $OLDPWD"; } > seen`)
	seen := func() string { b, _ := os.ReadFile(filepath.Join(x.dir, "seen")); return string(b) }
	w.till("09:30:00")
	lay := w.c.Layout()
	data := lay.ExtensionData("feeds")
	in, err := filepath.EvalSymlinks(data) // /tmp is a link on macOS
	if err != nil {
		t.Fatal(err)
	}
	want := "NESTBOX_EXT_CALLER=nestbox\nNESTBOX_EXT_DATA=" + data + "\nNESTBOX_EXT_DIR=" + x.dir + "\nNESTBOX_EXT_NAME=feeds\nPATH=" + filepath.Dir(lay.Bin()) +
		":/usr/bin:/bin\ninput 0\nin " + in + "\n"
	if got := seen(); got != want {
		t.Errorf("the first run got\n%swant\n%s", got, want)
	}
	w.till("10:00:00")
	if got := seen(); got != strings.Replace(want, "PATH=", "NESTBOX_EXT_SINCE="+stamp("09:30:00")+"\nPATH=", 1) {
		t.Errorf("the second got\n%s", got)
	}
}
