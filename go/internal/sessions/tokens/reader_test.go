package tokens

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudetext"
)

// write puts text into a transcript, as a time after nine o'clock wrote it.
func write(t *testing.T, path, text string, flag int, when time.Duration) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|flag, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(f.Close(), os.Chtimes(path, nine.Add(when), nine.Add(when))); err != nil {
		t.Fatal(err)
	}
}

// same has r count what a reader that knows nothing yet counts.
func same(t *testing.T, r *Reader, root, when string, from, to time.Duration) []Row {
	t.Helper()
	p := Period{From: nine.Add(from), To: nine.Add(to), GiveUp: nine.Add(from + time.Hour)} // the first hour is given up
	got, err := r.Count(context.Background(), root, p, nil)
	fresh, freshErr := new(Reader).Count(context.Background(), root, p, nil)
	if !reflect.DeepEqual(got, fresh) || errors.Is(err, ErrForm) != errors.Is(freshErr, ErrForm) || (err == nil) != (freshErr == nil) {
		t.Fatalf("%s:\n%+v %v\nfrom the beginning\n%+v %v", when, got, err, fresh, freshErr)
	}
	return got.Rows
}

func TestASecondCountReadsOnlyWhatIsNew(t *testing.T) {
	root := projects(t, map[string][]string{"p/s1.jsonl": {ownerLine("s1", "acme")}, "p/s2.jsonl": {ownerLine("s2", "home")}})
	one := filepath.Join(root, "p/s1.jsonl")
	line := func(id string, d time.Duration, out int) string {
		return answer(id, "s1", at(d), "large", 1, out, 0, 0, 0) + "\n"
	}
	write(t, one, strings.Repeat(`{"type":"user","message":"`+strings.Repeat("x", 1000)+`"}`+"\n", 200)+line("m1", time.Minute, 5), os.O_APPEND, 2*time.Minute)
	r := &Reader{}
	same(t, r, root, "the first", 0, 2*time.Minute)
	before := r.read
	half := line("m2", 4*time.Minute, 9)
	write(t, one, line("m1", 3*time.Minute, 7)+half[:40], os.O_APPEND, 5*time.Minute) // the call goes on, and a line is being written
	if rows := same(t, r, root, "a call that went on", 0, 5*time.Minute); len(rows) != 1 || rows[0].Calls != 1 || rows[0].Output != 7 {
		t.Fatalf("%+v", rows)
	}
	if n := r.read - before; n > 2000 {
		t.Fatalf("%d bytes read for a few hundred new ones", n)
	}
	write(t, one, half[40:], os.O_APPEND, 6*time.Minute)
	if rows := same(t, r, root, "the line is whole", 0, 6*time.Minute); rows[0].Calls != 2 || rows[0].Output != 16 {
		t.Fatalf("%+v", rows)
	}
	// Written anew, shorter and then longer than what was read: nothing of before counts.
	write(t, one, ownerLine("s1", "acme")+"\n"+line("m3", 7*time.Minute, 2), os.O_TRUNC, 8*time.Minute)
	if rows := same(t, r, root, "written anew, shorter", 0, 8*time.Minute); rows[0].Calls != 1 || rows[0].Output != 2 {
		t.Fatalf("%+v", rows)
	}
	write(t, one, strings.Repeat(line("m4", 8*time.Minute, 3), 50), os.O_TRUNC, 9*time.Minute)
	if rows := same(t, r, root, "written anew, longer", 0, 9*time.Minute); rows[0].Calls != 1 || rows[0].Output != 3 {
		t.Fatalf("%+v", rows)
	}
	// An earlier period after a later one, and a file that is gone.
	same(t, r, root, "a later hour", time.Hour, 2*time.Hour)
	same(t, r, root, "the earlier one again", -time.Hour, time.Hour)
	if err := os.Remove(one); err != nil {
		t.Fatal(err)
	}
	if rows := same(t, r, root, "removed", 0, time.Hour); len(rows) != 0 {
		t.Fatalf("%+v", rows)
	}
}

func TestALineInAnotherFormFailsTheCountsOfItsHourAlone(t *testing.T) {
	root := projects(t, map[string][]string{"p/s1.jsonl": {answer("m1", "s1", at(time.Minute), "large", 0, 1, 0, 0, 0)}})
	path := filepath.Join(root, "p/s1.jsonl")
	r := &Reader{}
	same(t, r, root, "before", 0, time.Hour)
	bad := strings.Replace(answer("m2", "s1", at(2*time.Minute), "large", 0, 1, 0, 0, 0), `"output_tokens":1,`, ``, 1)
	write(t, path, bad+"\n", os.O_APPEND, 3*time.Minute)
	for range 2 {
		if _, err := r.Count(context.Background(), root, Period{From: nine, To: nine.Add(time.Hour)}, nil); !errors.Is(err, ErrForm) {
			t.Fatalf("%v", err)
		}
	}
	write(t, path, answer("m3", "s1", at(61*time.Minute), "large", 0, 4, 0, 0, 0)+"\n", os.O_APPEND, 62*time.Minute)
	if rows := same(t, r, root, "the next hour", time.Hour, 2*time.Hour); len(rows) != 1 || rows[0].Output != 4 {
		t.Fatalf("%+v", rows)
	}
}

// Whatever is written and in whatever order it is counted, a reader that
// remembers counts what one that reads from the beginning does. Ten seeds find
// what is known to break it; before a release all forty run, with
// NESTBOX_ALL_SEEDS=1.
//
//gate:slow it writes and reads hundreds of transcripts for each seed
func TestAReaderThatRemembersCountsAsOneThatDoesNot(t *testing.T) {
	seeds := uint64(10)
	if os.Getenv("NESTBOX_ALL_SEEDS") == "1" {
		seeds = 40
	}
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { t.Parallel(); remembersAsOneThatDoesNot(t, seed) })
	}
}

func remembersAsOneThatDoesNot(t *testing.T, seed uint64) {
	rnd := rand.New(rand.NewPCG(seed, 1))
	root := projects(t, map[string][]string{"p/s0.jsonl": {ownerLine("s0", "acme")}})
	r := &Reader{}
	now, n := time.Duration(0), 0
	for step := range 25 {
		now += time.Duration(rnd.IntN(25)) * time.Minute
		for range rnd.IntN(4) {
			s := rnd.IntN(4)
			path := filepath.Join(root, "p", fmt.Sprintf("s%d.jsonl", s))
			var b strings.Builder
			for range 1 + rnd.IntN(4) {
				if rnd.IntN(3) > 0 {
					n++
				}
				switch model := "large"; rnd.IntN(14) {
				case 0:
					b.WriteString(ownerLine(fmt.Sprintf("s%d", s), "home") + "\n")
				case 1:
					b.WriteString(`{"type":"assistant"` + "\n")
				case 12:
					b.WriteString(`{"type":"assistant","message":{}}` + "\n")
				case 13:
					b.WriteString(`{"type":"assistant","timestamp":"` + at(now) + `"}` + "\n")
				case 2:
					model = claudetext.Synthetic
					fallthrough
				default:
					// A line can be carried along from an earlier session.
					b.WriteString(answer(fmt.Sprintf("m%d", n), fmt.Sprintf("s%d", rnd.IntN(4)), at(now-time.Duration(rnd.IntN(600))*time.Second), model, 1, rnd.IntN(50), 1, 1, 1) + "\n")
				}
			}
			text, flag := b.String(), os.O_APPEND
			if rnd.IntN(8) == 0 {
				flag = os.O_TRUNC
			} else if rnd.IntN(6) == 0 {
				text = text[:len(text)-1-rnd.IntN(20)]
			}
			write(t, path, text, flag, now)
		}
		from := now.Truncate(time.Hour) - time.Duration(rnd.IntN(3)/2)*time.Hour
		if rnd.IntN(10) == 0 {
			from = 0
		}
		same(t, r, root, fmt.Sprintf("seed %d, step %d", seed, step), from, max(now, from+time.Minute))
	}
}
