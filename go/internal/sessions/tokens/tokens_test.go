package tokens

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudecli"
)

var nine = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// at is a time after nine o'clock.
func at(d time.Duration) string { return nine.Add(d).Format("2006-01-02T15:04:05.000Z") }

// ownerLine is the record that says whose session it is.
func ownerLine(session, organization string) string {
	return fmt.Sprintf(`{"type":"session-owner","sessionId":%q,"accountUuid":"u","organizationUuid":%q}`, session, organization)
}

// answer is one line of a call's answer: what it used is in, out, written to
// the cache for five minutes and for an hour, and read from it.
func answer(id, session, time, model string, in, out, w5, w1h, read int) string {
	return fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"message":{"id":%q,"role":"assistant","model":%q,`+
		`"content":[{"type":"text","text":"words"}],"usage":{"input_tokens":%d,"cache_creation_input_tokens":%d,"cache_read_input_tokens":%d,`+
		`"output_tokens":%d,"cache_creation":{"ephemeral_5m_input_tokens":%d,"ephemeral_1h_input_tokens":%d}}}}`,
		session, time, id, model, in, w5+w1h, read, out, w5, w1h)
}

// projects is a folder of transcripts: each file's lines by its path.
func projects(t *testing.T, files map[string][]string) string {
	t.Helper()
	root := t.TempDir()
	for name, lines := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, nine.Add(5*time.Hour), nine.Add(5*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func count(t *testing.T, root string, from, to time.Duration) []Row {
	t.Helper()
	rows, err := Count(context.Background(), root, nine.Add(from), nine.Add(to))
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func want(t *testing.T, got []Row, rows ...Row) {
	t.Helper()
	if len(got) == 0 && len(rows) == 0 {
		return
	}
	if !reflect.DeepEqual(got, rows) {
		t.Fatalf("got\n%+v\nwant\n%+v", got, rows)
	}
}

func TestACallCountsOnceInTheHourOfItsFirstLineWithTheFiguresOfItsLast(t *testing.T) {
	root := projects(t, map[string][]string{"-srv-web/s1.jsonl": {
		ownerLine("s1", "acme"),
		answer("m1", "s1", at(59*time.Minute+58*time.Second), "large", 3, 1, 10, 0, 100),
		answer("m1", "s1", at(time.Hour+4*time.Second), "large", 3, 250, 10, 20, 100),
		answer("m2", "s1", at(30*time.Minute), "large", 1, 50, 0, 0, 7),
	}})
	acme := claudecli.HashID("acme")
	want(t, count(t, root, 0, 3*time.Hour), Row{Hour: nine, Organization: acme, Model: "large",
		Calls: 2, Input: 4, Output: 300, CacheWrite5m: 10, CacheWrite1h: 20, CacheRead: 107})
}

func TestACallCountsForItsOwnSessionInWhateverFileItStands(t *testing.T) {
	// s2 goes on from s1 under another account: its file carries s1's call along.
	root := projects(t, map[string][]string{
		"-srv-web/s1.jsonl": {ownerLine("s1", "home"), answer("m1", "s1", at(0), "large", 0, 10, 0, 0, 0)},
		"-srv-web/s2.jsonl": {answer("m1", "s1", at(0), "large", 0, 10, 0, 0, 0), ownerLine("s2", "acme"),
			answer("m2", "s2", at(time.Minute), "large", 0, 5, 0, 0, 0)},
	})
	rows := count(t, root, 0, time.Hour)
	if len(rows) != 2 {
		t.Fatalf("%+v", rows)
	}
	for _, r := range rows {
		if w := map[string]int64{claudecli.HashID("home"): 10, claudecli.HashID("acme"): 5}[r.Organization]; r.Calls != 1 || r.Output != w {
			t.Fatalf("%+v", rows)
		}
	}
}

func TestASubagentsCallsCountForTheSessionThatStartedIt(t *testing.T) {
	root := projects(t, map[string][]string{
		"-srv-web/s1.jsonl":                     {ownerLine("s1", "acme")},
		"-srv-web/s1/subagents/agent-a1.jsonl":  {answer("m1", "s1", at(0), "small", 0, 7, 0, 0, 0)},
		"-srv-web/s9/subagents/agent-a2.jsonl":  {answer("m2", "s1", at(0), "small", 0, 8, 0, 0, 0)},
		"-srv-web/s8.jsonl":                     {ownerLine("s8", "other")},
		"-srv-web/notes/nothing-of-claude.json": {"{}"},
	})
	// The session's own file was not written to for days; it still says whose it is.
	old := nine.Add(-72 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "-srv-web/s1.jsonl"), old, old); err != nil {
		t.Fatal(err)
	}
	want(t, count(t, root, 0, time.Hour), Row{Hour: nine, Organization: claudecli.HashID("acme"), Model: "small", Calls: 2, Output: 15})
}

func TestOnlyTheHoursAskedForAreCounted(t *testing.T) {
	root := projects(t, map[string][]string{"p/s1.jsonl": {
		answer("m0", "s1", at(-time.Second), "large", 0, 1, 0, 0, 0),
		answer("m1", "s1", at(0), "large", 0, 2, 0, 0, 0),
		answer("m2", "s1", at(90*time.Minute), "large", 0, 4, 0, 0, 0),
		answer("m3", "s1", at(2*time.Hour), "large", 0, 8, 0, 0, 0),
	}})
	want(t, count(t, root, 0, 2*time.Hour),
		Row{Hour: nine, Model: "large", Calls: 1, Output: 2},
		Row{Hour: nine.Add(time.Hour), Model: "large", Calls: 1, Output: 4})
	// A file not written to since is not read.
	want(t, count(t, root, 6*time.Hour, 7*time.Hour))
}

func TestWhatIsNoAnswerOfAModelIsLeftOut(t *testing.T) {
	root := projects(t, map[string][]string{"p/s1.jsonl": {
		`{"type":"user","message":{"role":"user","content":"what does an \"assistant\" do with \"usage\"?"}}`,
		answer("m1", "s1", at(0), "<synthetic>", 9, 9, 9, 9, 9),
		``,
		`{"type":"assistant","sess`,
		`{"type":"cost-state","sessionId":"s1","totalCostUSD":3}`,
		answer("m2", "s1", at(0), "large", 0, 2, 0, 0, 0),
	}})
	f, err := os.OpenFile(filepath.Join(root, "p/s1.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	half := answer("m3", "s1", at(time.Minute), "large", 0, 4, 0, 0, 0)
	if _, err := f.WriteString(half[:len(half)-1]); err != nil { // still being written
		t.Fatal(err)
	}
	if err := os.Chtimes(f.Name(), nine.Add(time.Hour), nine.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	want(t, count(t, root, 0, time.Hour), Row{Hour: nine, Model: "large", Calls: 1, Output: 2})
}

func TestAnAnswerInAFormNotKnownStopsTheCount(t *testing.T) {
	good := answer("m1", "s1", at(0), "large", 1, 2, 3, 4, 5)
	for _, c := range [][2]string{
		{`"id":"m1",`, ``}, {`"sessionId":"s1",`, ``}, {`"model":"large",`, ``},
		{`"timestamp":"` + at(0) + `",`, ``}, {`"timestamp":"` + at(0) + `"`, `"timestamp":"this morning"`},
		{`"input_tokens":1,`, ``}, {`"output_tokens":2,`, ``}, {`"cache_read_input_tokens":5,`, ``},
		{`"cache_creation_input_tokens":7,`, ``}, {`"usage"`, `"used"`}, {`"output_tokens":2`, `"output_tokens":"2"`},
	} {
		bad := strings.Replace(good, c[0], c[1], 1)
		if bad == good {
			t.Fatalf("nothing changed by %q", c[0])
		}
		root := projects(t, map[string][]string{"p/s1.jsonl": {answer("m0", "s1", at(0), "large", 0, 1, 0, 0, 0), bad}})
		if _, err := Count(context.Background(), root, nine, nine.Add(time.Hour)); !errors.Is(err, ErrForm) {
			t.Errorf("without %s: %v", c[0], err)
		}
	}
}

func TestAnAnswerInAnotherFormOutsideTheHoursIsPassedOver(t *testing.T) {
	broken := func(d time.Duration) string {
		return strings.Replace(answer("m9", "s1", at(d), "large", 1, 2, 3, 4, 5), `"output_tokens":2,`, ``, 1)
	}
	root := projects(t, map[string][]string{"p/s1.jsonl": {broken(-time.Minute), answer("m1", "s1", at(0), "large", 0, 1, 0, 0, 0), broken(time.Hour)}})
	want(t, count(t, root, 0, time.Hour), Row{Hour: nine, Model: "large", Calls: 1, Output: 1})
}

// An hour with an answer that does not read is left out once it is given up, and nothing
// else: until then there is no count.
func TestAnHourThatIsGivenUpIsLeftOutWhole(t *testing.T) {
	good := func(id string, d time.Duration) string { return answer(id, "s1", at(d), "large", 0, 1, 0, 0, 0) }
	figure := func(d time.Duration) string { return strings.Replace(good("m9", d), `"output_tokens":1,`, ``, 1) }
	timeless := strings.Replace(good("m9", 0), `"timestamp":"`+at(0)+`",`, ``, 1)
	hours := []string{good("m0", 10*time.Minute), good("m1", 70*time.Minute), good("m2", 130*time.Minute), good("m3", 190*time.Minute)}
	for name, c := range map[string]struct {
		other  []string // another transcript, written to last at two o'clock
		giveUp time.Duration
		left   string // the hours after nine left out; "none": there is no count
		rows   int
	}{
		"over for long enough":            {[]string{figure(80 * time.Minute)}, 2 * time.Hour, "1", 3},
		"not yet":                         {[]string{figure(80 * time.Minute)}, 2*time.Hour - time.Second, "none", 0},
		"two, one not yet":                {[]string{figure(0), figure(80 * time.Minute)}, time.Hour, "none", 0},
		"outside the hours":               {[]string{figure(-time.Minute), figure(4 * time.Hour)}, 0, "", 4},
		"no time, between two answers":    {[]string{good("m4", 20*time.Minute), timeless, good("m5", 61*time.Minute)}, 2 * time.Hour, "0 1", 2},
		"no time, between two, not yet":   {[]string{good("m4", 20*time.Minute), timeless, good("m5", 61*time.Minute)}, time.Hour, "none", 0},
		"no time, the last of its file":   {[]string{good("m4", 150*time.Minute), timeless}, 5 * time.Hour, "2 3", 2},
		"no time, the first of its file":  {[]string{timeless, good("m5", 61*time.Minute)}, 2 * time.Hour, "1", 3},
		"no time, after the hours":        {[]string{good("m4", 5*time.Hour), timeless}, 0, "", 4},
		"after the hours, in the last":    {[]string{figure(4*time.Hour + time.Minute)}, 0, "", 4},
		"no time, by one of Claude's own": {[]string{answer("x", "s1", at(65*time.Minute), "<synthetic>", 0, 0, 0, 0, 0), timeless, timeless, figure(75 * time.Minute)}, 2 * time.Hour, "1", 3},
	} {
		root := projects(t, map[string][]string{"p/s1.jsonl": hours, "p/s2.jsonl": c.other})
		got, err := new(Reader).Count(context.Background(), root, Period{From: nine, To: nine.Add(4 * time.Hour), GiveUp: nine.Add(c.giveUp)}, nil)
		if c.left == "none" {
			if !errors.Is(err, ErrForm) {
				t.Errorf("%s: %+v %v", name, got, err)
			}
			continue
		}
		var left []string
		for h := range 4 {
			if got.Left[nine.Add(time.Duration(h)*time.Hour)] != nil {
				left = append(left, fmt.Sprint(h))
			}
		}
		if err != nil || strings.Join(left, " ") != c.left || len(left) != len(got.Left) || len(got.Rows) != c.rows {
			t.Errorf("%s: left out %q, %+v %v", name, left, got, err)
		}
	}
}

func TestNoTranscriptsAreNoRowsAndACountGivenUpIsAnError(t *testing.T) {
	want(t, count(t, filepath.Join(t.TempDir(), "none"), 0, time.Hour))
	root := projects(t, map[string][]string{"p/s1.jsonl": {answer("m1", "s1", at(0), "large", 0, 1, 0, 0, 0)}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Count(ctx, root, nine, nine.Add(time.Hour)); !errors.Is(err, context.Canceled) {
		t.Fatalf("a count that was given up: %v", err)
	}
}
