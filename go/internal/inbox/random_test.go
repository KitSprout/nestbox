package inbox_test

// Random runs of the inbox: sessions, messages, lists that change, turns that end in every
// way, lines and hooks that are lost, answers, stops, archivings and starts of the warden,
// in any order. Whatever happened, no message is given twice, none comes into another
// session than its own, and once nobody does anything more no turn begins and no message is
// left without a next step or a reason.
//
// A few runs are made with every test. For more of them, from the seed 1000 on:
//
//	NESTBOX_RANDOM_RUNS=1000+200 go test ./internal/inbox -run TestRandomRunsOfTheInbox
//
// One that fails names its seed and shows its last steps; the seed alone, 1234+1, repeats it.

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/question"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/inbox"
	"nestbox/internal/store"
)

// sim is one run.
type sim struct {
	*world
	seed     int64
	r        *rand.Rand
	log      []string
	taken    int                 // lines moved to queues
	queue    map[string][]string // by session
	seen     map[string][]string
	freed    map[string]bool // acted on by the user since
	target   map[string]string
	folder   map[string]string
	n        int // the texts asked for
	empty    int
	up       map[string]bool
	box_     map[string]bool
	arch     map[string]bool
	asked    int
	auto, in bool
	perm     map[string]bool
}

func (s *sim) say(f string, a ...any) {
	s.log = append(s.log, s.h.Clock.Now().Format("02 15:04:05.000 ")+fmt.Sprintf(f, a...))
}

var givenText = regexp.MustCompile(`\[nestbox message (msg-[\w-]+) `)

func (s *sim) note(session, text string) {
	for _, m := range givenText.FindAllStringSubmatch(text, -1) {
		id := m[1]
		if len(s.seen[id]) > 0 && !s.freed[id] {
			s.bad("%s given again: %v then %s", id, s.seen[id], session)
		}
		delete(s.freed, id)
		s.seen[id] = append(s.seen[id], session)
		if t := s.target[id]; t != "" && t != session && s.folder[t] != "" && !strings.HasPrefix(t, "folder:") {
			s.bad("%s for %s given to %s", id, t, session)
		}
	}
}
func (s *sim) bad(f string, a ...any) {
	s.t.Helper()
	l := s.log
	if len(l) > 120 {
		l = l[len(l)-120:]
	}
	s.t.Fatalf("seed %d: %s\n%s", s.seed, fmt.Sprintf(f, a...), strings.Join(l, "\n"))
}

// adv lets time pass; a session takes its line within a second or two.
func (s *sim) adv(d time.Duration) {
	end := s.h.Clock.Now().Add(d)
	s.h.Settle()
	for {
		s.pull()
		next, ok := s.h.Clock.Next()
		if s.auto && !s.in && slices.ContainsFunc(slices.Collect(maps.Keys(s.queue)), func(x string) bool { return s.up[x] && len(s.queue[x]) > 0 && s.status[x] == "idle" }) {
			s.in = true
			s.step(true)
			s.in = false
			if one := s.h.Clock.Now().Add(time.Second); one.Before(end) {
				s.h.Advance(time.Second)
			}
			continue
		}
		if !ok || next.After(end) {
			break
		}
		s.h.AdvanceTo(next)
	}
	if end.After(s.h.Clock.Now()) {
		s.h.AdvanceTo(end)
	}
}

func (s *sim) pull() {
	for ; s.taken < len(s.lines); s.taken++ {
		to, text, _ := strings.Cut(s.lines[s.taken], " ")
		s.queue[to] = append(s.queue[to], text)
		s.say("line -> %s: %.60s", to, text)
	}
}

// hook runs a UserPromptSubmit
func (s *sim) hook(session, prompt string) {
	f := s.folder[session]
	s.n++
	id := strconv.Itoa(s.n)
	if s.status[session] == "idle" {
		s.status[session] = "busy"
	}
	s.h.Signal(f, session, "UserPromptSubmit", map[string]string{"prompt": prompt})
	switch s.r.Intn(12) {
	case 0:
		s.say("%s prompt, hook asks nothing", session)
		return
	case 1:
		s.say("restart between signal and text")
		s.restart()
	}
	text := s.c.Text(hooktext.Request{Event: "UserPromptSubmit", Folder: f, Session: session, Login: true, ID: id}).Context
	s.say("%s prompt %.40q -> %d chars %.60q", session, prompt, len(text), text)
	s.note(session, text)
	if prompt != "hi" && !strings.Contains(text, "[nestbox message") && !strings.Contains(text, "unread message") && !strings.Contains(text, "AskUserQuestion") {
		s.empty++
	}
	if text != "" && s.r.Intn(10) != 0 {
		s.h.Call(coretest.HookOf(f, session, "UserPromptSubmit"), false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: "UserPromptSubmit", ID: id})
	}
	if strings.Contains(text, "AskUserQuestion") && s.r.Intn(10) != 0 {
		s.adv(time.Second)
		s.box(f, session)
		s.box_[session] = true
		s.say("box in %s", session)
	}
}

func (s *sim) step(calm bool) {
	s.pull()
	for s.asked < len(s.asks) { // new sessions
		a := s.asks[s.asked]
		s.asked++
		s.say("new session %s asked for", a.id())
		if s.r.Intn(6) == 0 {
			s.notOpen(a)
			s.say("which does not open")
			continue
		}
		s.folder[a.id()] = a.folder
		s.up[a.id()] = true
		s.comesUp(a)
		s.adv(time.Second)
		if s.arms(a) {
			s.hook(a.id(), a.line)
		} else {
			s.say("which is not woken")
		}
	}
	var open []string
	for id := range s.folder {
		if s.up[id] {
			open = append(open, id)
		}
	}
	slices.Sort(open)
	for _, id := range open {
		f := s.folder[id]
		switch st := s.status[id]; {
		case st == "idle" && len(s.queue[id]) > 0:
			l := s.queue[id][0]
			s.queue[id] = s.queue[id][1:]
			if s.r.Intn(15) == 0 {
				s.say("%s ignores its line", id)
				continue
			}
			s.hook(id, l)
		case st == "busy" && len(s.queue[id]) > 0 && s.r.Intn(2) == 0:
			l := s.queue[id][0]
			s.queue[id] = s.queue[id][1:]
			s.say("mid-turn")
			s.hook(id, l)
		case st == "waiting" && s.box_[id] && (calm || s.r.Intn(3) == 0):
			delete(s.box_, id)
			a := []string{"Bring it in", "Later", "do something else"}[s.r.Intn(3)]
			s.status[id] = "busy"
			s.n++
			rid := strconv.Itoa(s.n)
			s.h.Signal(f, id, "PostToolUse", map[string]any{"tool_name": "AskUserQuestion",
				"tool_response": map[string]any{"answers": map[string]string{question.Text(f, 1, "box/web/1"): a}}})
			text := s.c.Text(hooktext.Request{Event: "PostToolUse", Folder: f, Session: id, Login: true, ID: rid}).Context
			s.say("%s answers %s -> %.60q", id, a, text)
			s.note(id, text)
			if text != "" && s.r.Intn(10) != 0 {
				s.h.Call(coretest.HookOf(f, id, "PostToolUse"), false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: "PostToolUse", ID: rid})
			}
		case st == "busy" && (calm || s.r.Intn(2) == 0):
			how := "Stop"
			if !calm {
				how = []string{"Stop", "Stop", "Stop", "Interrupt", "StopFailure"}[s.r.Intn(5)]
			}
			s.say("%s %s", id, how)
			s.adv(time.Second)
			s.endsBy(f, id, how)
		}
	}
	s.pull()
}

func (s *sim) message() string {
	var all []string
	for id := range s.seen {
		all = append(all, id)
	}
	for id := range s.target {
		all = append(all, id)
	}
	slices.Sort(all)
	if len(all) == 0 {
		return ""
	}
	return all[s.r.Intn(len(all))]
}

var randomLists = []string{
	`{way = "automatic"}`,
	`{way = "automatic", session = "notes/2"}, {way = "automatic"}`,
	`{way = "ask_first", session = "notes/1"}, {way = "ask_first"}`,
	`{kind = "reply", way = "next_turn"}, {way = "scheduled", timing = {every = "30m"}, session = "notes/2"}, {way="automatic"}`,
	`{way = "automatic", content = "one_line"}`,
	`{way = "next_turn", session = "notes/1"}, {way = "next_turn"}`,
	`{way = "automatic", session = "notes/new"}, {way = "automatic"}`,
	`{way = "scheduled", timing = {every = "30m"}, session = "notes/new"}, {way = "automatic"}`,
	``,
}

func randomRun(t *testing.T, seed int64, wide bool) {
	r := rand.New(rand.NewSource(seed))
	v := randomLists[r.Intn(len(randomLists))]
	extra := ""
	if wide && r.Intn(2) == 0 {
		extra = "[inbox.notice]\nway = [\"next_turn\", \"automatic\"]\nshow_in = \"entry/1\"\n"
	} else if wide && r.Intn(2) == 0 {
		extra = "[inbox.notice]\nway = [\"automatic\", \"scheduled\"]\nshow_in = \"notes/2\"\ntiming = {at = [\"09:00\", \"18:00\"]}\n"
	}
	w := newWorld(t, opt{settings: "[defaults]\ndeliver = [" + v + "]\n" + extra})
	exec := func(q string) {
		if err := w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(q); return err }); err != nil {
			t.Fatal(err)
		}
	}
	full := false
	account := ""
	s := &sim{seed: seed, perm: map[string]bool{}, world: w, r: r, queue: map[string][]string{}, seen: map[string][]string{}, freed: map[string]bool{}, target: map[string]string{},
		folder: map[string]string{"a": "notes", "b": "notes", "s": "web", "e": "entry"}, up: map[string]bool{"a": true, "b": true, "s": true, "e": true}, box_: map[string]bool{}, arch: map[string]bool{}}
	s.idle("a", "notes", "1", 0)
	s.idle("b", "notes", "2", 0)
	s.idle("s", "web", "1", 0)
	s.idle("e", "entry", "1", 0)
	s.adv(2 * time.Minute)
	ids := []string{"a", "b", "s", "e"}
	lines := func() string { return v }
	s.say("list %s", lines())
	for i := 0; i < 90; i++ {
		x := ids[r.Intn(4)]
		if wide {
			switch r.Intn(30) {
			case 0:
				d := []time.Duration{10 * time.Second, 3 * time.Minute, 2 * time.Hour}[r.Intn(3)]
				s.say("clock back %s", d)
				if r.Intn(3) == 0 {
					s.say("no, it sleeps")
					s.h.Clock.Sleep(d)
				} else {
					s.h.Clock.SetBack(d)
				}
			case 1:
				if s.up[x] && s.status[x] == "busy" {
					s.say("%s fails at the limit", x)
					s.fails(s.folder[x], x, "rate_limit")
				}
			case 2:
				if s.up[x] && s.status[x] == "busy" {
					s.say("%s at a permission prompt", x)
					s.status[x] = "waiting"
					s.h.Signal(s.folder[x], x, "Notification", map[string]string{"notification_type": "permission_prompt"})
					s.perm[x] = true
				}
			case 3:
				if account == "" {
					account = "A"
					for _, id := range ids {
						s.of(id, "A")
					}
				} else if account == "A" {
					account = "B"
				} else {
					account = "A"
				}
				s.say("account %s", account)
				s.account(account)
			case 4:
				if full {
					exec("DROP TRIGGER random_full")
					exec("DROP TRIGGER random_full2")
				} else {
					exec("CREATE TRIGGER random_full BEFORE INSERT ON inbox_progress BEGIN SELECT RAISE(FAIL, 'full'); END")
					exec("CREATE TRIGGER random_full2 BEFORE UPDATE ON inbox_history BEGIN SELECT RAISE(FAIL, 'full'); END")
				}
				full = !full
				s.say("disk full %v", full)
			}
			for _, id := range slices.Sorted(maps.Keys(s.perm)) { // in one order, so that a seed says it all
				if r.Intn(4) == 0 {
					delete(s.perm, id)
					if s.up[id] {
						s.status[id] = "busy"
						s.say("%s goes on", id)
						s.h.Signal(s.folder[id], id, "PostToolUse", map[string]string{"tool_name": "Bash"})
					}
				}
			}
		}
		switch k := r.Intn(24); {
		case k < 8:
			to := []string{"a", "b", "notes", "s", "e", "web", ""}[r.Intn(7)]
			from := ids[r.Intn(4)]
			if from == to {
				break
			}
			body := strings.Repeat("x", []int{5, 100, 3000, 12000}[r.Intn(4)])
			d := func(d *inbox.Draft) {}
			if r.Intn(6) == 0 {
				d = func(d *inbox.Draft) { d.ExpiresAt = s.h.Clock.Now().Add(time.Duration(r.Intn(40)) * time.Minute) }
			}
			rep, err := s.send(from, to, body, d)
			if err != nil {
				s.say("send refused %v", err)
				break
			}
			if s.folder[to] != "" {
				s.target[rep.ID] = to
			} else {
				s.target[rep.ID] = "folder:" + to
			}
			s.say("%s sends %s to %q (%d): %v", from, rep.ID, to, len(body), rep.Next)
		case k < 10:
			if s.up[x] && s.status[x] == "idle" {
				s.said(x, 0)
				s.hook(x, "hi")
			} else if s.up[x] && s.box_[x] {
				delete(s.box_, x)
				s.status[x] = "busy"
				s.hook(x, "hi")
			}
		case k == 10:
			s.say("restart")
			s.restart()
		case k == 11 || k == 12:
			d := []time.Duration{5 * time.Second, 40 * time.Second, 10 * time.Minute, 3 * time.Hour, 26 * time.Hour}[r.Intn(5)]
			s.say("advance %s", d)
			s.adv(d)
		case k == 13 && s.up[x]:
			s.say("service of %s stops", x)
			s.up[x] = false
			delete(s.status, x)
			s.queue[x] = nil
			delete(s.box_, x)
			s.stop(x)
		case k == 14 && !s.up[x] && !s.arch[x]:
			s.say("%s is back", x)
			s.up[x] = true
			s.status[x] = "idle"
			s.resume(x)
		case k == 15 && r.Intn(3) == 0 && x != "s":
			s.say("%s archived", x)
			s.up[x], s.arch[x] = false, true
			delete(s.status, x)
			s.queue[x] = nil
			delete(s.box_, x)
			s.end(x)
		case k == 16:
			v = randomLists[r.Intn(len(randomLists))]
			s.say("list %s", v)
			s.settings(w.h.Layout.HostSettings, "[defaults]\ndeliver = ["+v+"]\n"+extra)
		case k == 17:
			if id := s.message(); id != "" {
				st := []string{"read", "unread"}[r.Intn(2)]
				rr := s.h.Call(coretest.Terminal(), false, inbox.OpMark, inbox.MarkArgs{ID: id, State: st})
				s.say("mark %s %s %v", id, st, rr.OK)
				s.freed[id] = true
				s.h.Settle()
			}
		case k == 18 && s.up[x]:
			if id := s.message(); id != "" {
				op := []string{inbox.OpRead, inbox.OpClaim}[r.Intn(2)]
				_, e := s.tool(s.folder[x], x, op, inbox.IDArgs{ID: id})
				s.say("%s %s %s %v", x, op, id, e)
				if op == inbox.OpClaim {
					s.freed[id] = true
					s.target[id] = ""
				}
				s.h.Settle()
			}
		case k == 19:
			if id := s.message(); id != "" {
				to := ids[r.Intn(4)]
				rr := s.h.Call(coretest.Terminal(), false, inbox.OpReassign, inbox.ReassignArgs{ID: id, To: to})
				s.say("reassign %s %s %v", id, to, rr.OK)
				if rr.OK {
					s.freed[id] = true
					s.target[id] = to
				}
				s.h.Settle()
			}
		}
		if r.Intn(3) > 0 {
			s.step(false)
		}
		s.adv(time.Duration(r.Intn(4000)) * time.Millisecond)
	}
	// quiet
	s.auto = true
	if full {
		exec("DROP TRIGGER random_full")
		exec("DROP TRIGGER random_full2")
	}
	for _, id := range slices.Sorted(maps.Keys(s.perm)) { // in one order, so that a seed says it all
		if s.up[id] && s.status[id] == "waiting" {
			s.status[id] = "busy"
		}
	}
	if account != "" {
		s.account("A")
	}
	s.say("---- quiet, list %s", v)
	for _, id := range slices.Sorted(maps.Keys(s.folder)) {
		if !s.up[id] && !s.arch[id] && !strings.HasPrefix(id, "o") {
			s.up[id] = true
			s.status[id] = "idle"
			s.resume(id)
		}
	}
	spin := func(n int, d time.Duration) {
		for i := 0; i < n; i++ {
			s.step(true)
			s.adv(d)
		}
	}
	spin(20, 2*time.Second)
	spin(20, 40*time.Second)
	spin(60, time.Hour)
	at, e := len(s.lines), s.empty
	asked := len(s.asks)
	spin(30, time.Hour)
	n, tells := 0, 0
	for _, l := range s.lines[at:] {
		if strings.Contains(l, "nestbox: notice") {
			tells++
		} else {
			n++
		}
	}
	if n > 3 || tells > 5 || len(s.asks)-asked > 0 {
		s.bad("lines go on: %d, empty %d, asks %d", n, s.empty-e, len(s.asks)-asked)
	}
	for _, row := range s.list(inbox.ListArgs{}).Messages {
		if row.Next == nil && row.Unclaimed == nil && row.State != "failed" {
			s.bad("%s has no step and no reason: %+v", row.ID, row)
		}
		if row.Next != nil && slices.Contains([]string{"automatic", "ask", "new_session", "scheduled"}, row.Next.What) {
			s.bad("%s is stuck at %s: %+v", row.ID, row.Next.What, row.Unclaimed)
		}
	}
}

// randomRuns are the seeds of the runs that every test makes. 161 once began a turn after
// another without end.
var randomRuns = []int64{161, 7, 42, 58}

func TestRandomRunsOfTheInbox(t *testing.T) {
	t.Parallel()
	seeds := randomRuns
	if from, n, ok := strings.Cut(os.Getenv("NESTBOX_RANDOM_RUNS"), "+"); ok {
		first, err := strconv.ParseInt(from, 10, 64)
		many, err2 := strconv.Atoi(n)
		if err != nil || err2 != nil {
			t.Fatal("NESTBOX_RANDOM_RUNS is <first seed>+<how many>")
		}
		seeds = nil
		for i := range many {
			seeds = append(seeds, first+int64(i))
		}
	}
	for _, seed := range seeds {
		for _, wide := range []bool{false, true} { // wide: with notices, limits, accounts, a full disk and a clock set back
			if wide && os.Getenv("NESTBOX_RANDOM_RUNS") == "" {
				continue // these take long
			}
			t.Run(fmt.Sprintf("%d wide=%v", seed, wide), func(t *testing.T) { t.Parallel(); randomRun(t, seed, wide) })
		}
	}
}
