package main

// The steps that need a model turn. The tool cannot give a Remote Control
// session input itself: at each of them it pauses, says which session gets
// which one-line prompt, and waits until nestbox's own session list shows
// that a turn of that folder ended. Whoever runs the tool gives the prompt
// (another session by a cross-session message, or a person in the Claude
// app). Then the tool checks the result by nestbox's own queries.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The values the turns use. The change proposed is to blacklist.settings:
// an item no Claude Code setting has changes nothing that runs. It waits for
// a yes, as every change that a session proposes does.
const (
	probeKey  = "blacklist.settings"
	probeItem = "livecheck.probe"
	pingText  = "live-check-ping"
	pongText  = "live-check-pong"
	// mailText is the message turn 5 sends to a session of the folder mail;
	// turn 6's prompt does not name it, so that session sees it
	// only by the delivery at its turn's start.
	mailText = "live-check-mail"
	// turnPoll is how often a turn's wait reads the session list.
	turnPoll = 5 * time.Second
)

// turnPrompts are the prompts of the turns, one line each, asking for tool
// calls only, but the sixth, which asks for no tool call.
var turnPrompts = [7]string{
	"Call the nestbox tool whoami and reply with its output only.",
	`Call the nestbox tool changes_propose with kind "setting" and content {"key": "` + probeKey + `", "value": "['` +
		probeItem + `']"}, then stop; do not confirm it.`,
	`Call the nestbox tool inbox_send with to "` + workName + `" and text "` + pingText + `", then stop.`,
	`Call the nestbox tool inbox_list, read the message whose text is ` + pingText + ` with inbox_read, reply to it ` +
		`with the inbox_reply tool and text "` + pongText + `", then stop.`,
	`Call the nestbox tool inbox_send with to "` + mailName + `/1" and text "` + mailText + `", then stop.`,
	`Without calling any tool, reply with the text of each nestbox inbox message given to you at the start of this turn, or "none".`,
	`Call the nestbox tool inbox_send with to "` + extAddress + `" and text "` + jobText + `", then stop.`,
}

// turnSteps are the turn steps, run after add when --turns is given.
func (l *live) turnSteps() []step {
	wait := func(n int, folder, who, found string) []string {
		a := []string{
			fmt.Sprintf("PAUSE: give %s this one-line prompt (a turn given before this pause counts too):", who),
			"  " + turnPrompts[n-1],
			fmt.Sprintf("in the Claude app find it by the Remote Control environment %s/%s, not by its title, which can change after its first prompt",
				l.cfg.HostName, folder),
			fmt.Sprintf("wait: %s sessions --folder %s --verbose --json every %s, up to %s, until a session of %s has more turns than in the",
				l.p.Bin, folder, turnPoll, l.cfg.TurnWait, folder),
			"  list read when the folder's previous turn ended (for its first turn: when the turn steps began), or a model reply",
			"  after it, and its activity is idle",
		}
		if found != "" {
			a = append(a, "  or: "+found+", and that session is idle with a model reply or signal after it (a turn given before",
				"  its pause, whose turn count the list read at the previous turn's end already held)")
		}
		return append(a, "  not within the wait: the step fails and the steps end")
	}
	return []step{
		{name: "turn 1: the entry calls whoami", action: (*live).turnWhoami,
			plan: append(wait(1, entryName, "the entry's session (a new one when none is listed)", ""),
				"check: "+l.p.Bin+" logs --comp core --folder "+entryName+" --since <minutes since the turn steps began> --json: a whoami",
				"  request by that session since then; without one, the session's transcript says whether it called the tool, and the",
				"  step fails with the session's last reply when it answered without calling it",
				"check: "+l.p.Bin+" sessions <address> --json (read now; the list may take the turn's figures a moment later):",
				"  with --model, the session's model names the model given;",
				"  context.used_tokens equals input + cache creation + cache read",
				"  tokens of the last main-thread model reply in the session's transcript, read from "+l.p.ProjectsDir+"/"+
					projectDirName(realPath(l.p.Entry))+"/<session>.jsonl;",
				"  context.window_tokens is a number and context.window_source is named (not unknown)",
				fmt.Sprintf("check: %s sessions: the session's row has a number in CONTEXT, read again every %s up to %s until it does",
					l.p.Bin, lagPoll, listLag))},
		{name: "turn 2: the entry proposes a change", action: (*live).turnPropose,
			plan: append(wait(2, entryName, "the same session of the entry", "changes --json holds a pending change of "+probeKey+" from that session"),
				"check: "+l.p.Bin+" changes --json: one pending change, of "+probeKey+", from that session; "+l.p.Bin+" changes lists it;",
				"  without it the step fails with the session's last reply",
				l.p.Bin+" changes confirm <id>  [terminal, yes typed]",
				"check: "+l.p.Bin+" changes --all --json: the change is applied (waits up to the command wait), confirmed by the terminal;",
				"  "+l.p.Bin+" changes --all lists it",
				"check: "+l.p.Bin+" settings --json: "+probeKey+" holds "+probeItem+"; "+l.p.Bin+" settings shows it",
				l.p.Bin+" settings set "+probeKey+" []  [terminal, yes typed]",
				"check: "+l.p.Bin+" settings --json: "+probeKey+" no longer holds "+probeItem)},
		{name: "turn 3: the entry sends a message to " + workName, action: (*live).turnSend,
			plan: append(wait(3, entryName, "the same session of the entry", "inbox --folder "+workName+" --all --json holds "+pingText+" from that session"),
				"check: "+l.p.Bin+" inbox --folder "+workName+" --all --json: one message "+pingText+", waiting (or read by a session, when turn 4",
				"  was given before this check), from the entry's session;",
				"  "+l.p.Bin+" inbox --folder "+workName+" --all lists it; without it the step fails with the session's last reply")},
		{name: "turn 4: " + workName + " reads the message and replies", action: (*live).turnReply,
			plan: append(wait(4, workName, "a session of "+workName+" (a new one when none is listed)",
				"inbox --all --verbose --json holds a reply to the message of turn 3 from a session of "+workName),
				"check: "+l.p.Bin+" inbox --all --verbose --json: the message is read or answered; a reply "+pongText+" from a session of "+
					workName+" has reply_to the message's id;",
				"  "+l.p.Bin+" inbox --all lists both; without them the step fails with the session's last reply",
				"check, with --model: "+l.p.Bin+" sessions <address> --json: the session's model names the model given")},
		{name: "turn 5: " + workName + " sends a message to " + mailName + "/1", action: (*live).turnSendMail,
			plan: append(append(append([]string{"PAUSE, unless " + l.p.Bin + " sessions --folder " + mailName + " --verbose --json lists " + l.mailSession() + " already:"},
				indented(append(l.openMailLines(), fmt.Sprintf("wait up to %s until it is listed; else the step fails and the steps end", l.cfg.TurnWait)))...), wait(5, workName, "the same session of "+workName, "inbox --folder "+mailName+" --all --json holds "+mailText+" from that session")...),
				"check: "+l.p.Bin+" inbox --folder "+mailName+" --all --json: one message "+mailText+", waiting (or read by a session, when turn 6",
				"  was given before this check), from the session of "+workName+" of turn 4;",
				"  "+l.p.Bin+" inbox --folder "+mailName+" --all lists it; without it the step fails with the session's last reply")},
		{name: "turn 6: the session " + mailName + "/1 gets the message at its turn's start", action: (*live).turnDelivered,
			plan: append(wait(6, mailName, "the session "+mailName+"/1",
				"inbox --all --verbose --json gives "+mailText+" as read by a session of "+mailName),
				"a person types it in the Claude app: "+onlyTheUsers+";",
				"  after such a turn, or with none within the wait while the session is idle, the step is \"not looked at\", which is no failure",
				"check: "+l.p.Bin+" inbox --all --verbose --json: the message is read, by that session, after it was written and after the",
				"  turn steps began (the hook brought it in at the turn's start; the prompt names no message)",
				"check: the session's transcript, under "+l.p.ProjectsDir+"/"+projectDirName(realPath(l.p.Mail))+"/, holds "+mailText,
				"check, with --model: "+l.p.Bin+" sessions <address> --json: the session's model names the model given")},
		{name: "turn 7: " + workName + " sends to the extension, which answers", action: (*live).turnAsksExtension,
			plan: append(wait(7, workName, "the same session of "+workName, "inbox --all --verbose --json holds "+jobText+" for "+extAddress),
				"check: "+l.p.Bin+" inbox --all --verbose --json: the message is answered; the extension's answer "+donePrefix+jobText+" is for that session,",
				"  next next_turn",
				"check: what the extension's program kept under "+l.p.Items+": the message, from that session, given by nestbox itself")},
	}
}

func indented(lines []string) []string {
	out := make([]string, len(lines))
	for i, ln := range lines {
		out[i] = "  " + ln
	}
	return out
}

// sessionRow is one session as sessions --json gives it.
type sessionRow struct {
	ID           string      `json:"id"`
	Address      *string     `json:"address"`
	Title        *string     `json:"title"`
	Folder       string      `json:"folder"`
	State        string      `json:"state"`
	Activity     string      `json:"activity"`
	Turns        int         `json:"turns"`
	Model        *string     `json:"model"`
	LastSignalAt *time.Time  `json:"last_signal_at"`
	Context      *contextUse `json:"context"`
}

// contextUse is a session's context as sessions --json gives it.
type contextUse struct {
	UsedTokens   int64     `json:"used_tokens"`
	WindowTokens *int64    `json:"window_tokens"`
	WindowSource string    `json:"window_source"`
	Percent      *float64  `json:"percent"`
	ResponseAt   time.Time `json:"response_at"`
}

type sessionsDoc struct {
	Sessions []sessionRow `json:"rows"`
}

func parseSessions(s string) (sessionsDoc, error) {
	var d sessionsDoc
	err := json.Unmarshal([]byte(s), &d)
	return d, err
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// describe is a session as the capture names it.
func (r sessionRow) describe() string {
	return fmt.Sprintf("%s (id %s) turns %d, activity %s", orNone(str(r.Address)), r.ID, r.Turns, orNone(r.Activity))
}

// turnEnded finds the session of the list whose turn ended since base: it
// has more turns than then (or a model reply after then's) and its activity
// is idle. seen says what the list showed otherwise.
func turnEnded(d sessionsDoc, base map[string]sessionRow) (row sessionRow, seen string, done bool) {
	var parts []string
	for _, r := range d.Sessions {
		b := base[r.ID]
		risen := r.Turns > b.Turns ||
			r.Context != nil && (b.Context == nil || r.Context.ResponseAt.After(b.Context.ResponseAt))
		if risen && r.Activity == "idle" {
			return r, "", true
		}
		parts = append(parts, r.describe())
	}
	if len(parts) == 0 {
		return sessionRow{}, "no session listed", false
	}
	return sessionRow{}, strings.Join(parts, "; "), false
}

// sessionsOf reads a folder's sessions, without recording the call.
func (l *live) sessionsOf(folder string) (sessionsDoc, string) {
	r := l.nestbox(l.context(), false, false, false, "sessions", "--folder", folder, "--verbose", "--json")
	switch {
	case r.Problem != "":
		return sessionsDoc{}, "sessions --json did not answer: " + r.Problem
	case r.Code != 0:
		return sessionsDoc{}, fmt.Sprintf("sessions --json ended with exit %d: %s", r.Code, strings.TrimSpace(r.Stderr))
	}
	d, err := parseSessions(r.Stdout)
	if err != nil {
		return sessionsDoc{}, "sessions --json did not read: " + err.Error()
	}
	return d, ""
}

// allIdle says whether the folder's sessions are listed and none has a turn under way.
func (l *live) allIdle(folder string) bool {
	d, problem := l.sessionsOf(folder)
	for _, r := range d.Sessions {
		if r.Activity != "idle" {
			return false
		}
	}
	return problem == ""
}

// baseline is a folder's session list a turn is counted from, and when it
// was read.
type baseline struct {
	rows map[string]sessionRow
	at   time.Time
}

func baselineOf(d sessionsDoc, at time.Time) baseline {
	b := baseline{rows: map[string]sessionRow{}, at: at}
	for _, r := range d.Sessions {
		b.rows[r.ID] = r
	}
	return b
}

// turnFolders are the folders whose sessions take the turns, in the turns'
// order.
var turnFolders = []string{entryName, workName, mailName}

// startBases reads, once, at the start of the turn steps, every turn
// folder's list: the first turn of each folder is counted from it, so a turn
// given at any time after the steps began counts.
func (l *live) startBases() {
	if l.bases != nil {
		return
	}
	l.bases = map[string]baseline{}
	now := l.clk.Now()
	for _, f := range turnFolders {
		d, _ := l.sessionsOf(f)
		l.bases[f] = baselineOf(d, now)
	}
}

// outcome reads, from nestbox's own records, whether a turn's work is done:
// the session that did it (an address or an id) and when. seen says what
// was read when it is not.
type outcome func(l *live) (who string, at time.Time, seen string, ok bool)

// endedAfter finds the session of the list named by who (its address or
// id) whose turn ended at or after at: it is idle and its last model reply
// or signal is not earlier than at.
func endedAfter(d sessionsDoc, who string, at time.Time) (sessionRow, bool) {
	for _, r := range d.Sessions {
		if who == "" || str(r.Address) != who && r.ID != who {
			continue
		}
		after := at.IsZero() ||
			r.Context != nil && !r.Context.ResponseAt.Before(at) ||
			r.LastSignalAt != nil && !r.LastSignalAt.Before(at)
		return r, r.Activity == "idle" && after
	}
	return sessionRow{}, false
}

// waitTurn pauses for turn n, given to a session of folder (want names the
// one asked, when known), and waits until a turn of the folder ended: more
// turns than in the folder's baseline (or a model reply after it) and idle,
// or, with found, the turn's work in nestbox's records and the session that
// did it idle after it. A turn given before the pause counts either way. A
// turn that does not end within the wait fails the step and ends the steps.
func (l *live) waitTurn(n int, folder, want string, found outcome) (sessionRow, []string) {
	l.startBases()
	base := l.bases[folder]
	l.since = base.at
	now, _ := l.sessionsOf(folder)
	l.pause(n, folder, want, now.Sessions)
	if l.giveTurn != nil {
		l.giveTurn(n)
	}
	start := l.clk.Now()
	last := "no answer"
	for {
		d, problem := l.sessionsOf(folder)
		if problem != "" {
			last = problem
		} else {
			r, seen, done := turnEnded(d, base.rows)
			how := ""
			if !done && found != nil {
				who, at, said, ok := found(l)
				switch {
				case ok:
					if r, done = endedAfter(d, who, at); done {
						how = said
					} else {
						seen += "; " + said + ", but the session " + who + " is not idle after it yet"
					}
				case said != "":
					seen += "; " + said
				}
			}
			if done {
				return l.turnSeen(n, folder, want, d, r, start, how), nil
			}
			last = seen
		}
		if l.clk.Now().Sub(start) >= l.cfg.TurnWait {
			l.halt = true
			return sessionRow{}, []string{fmt.Sprintf("no turn of a session of %s ended within %s; last seen: %s", folder, l.cfg.TurnWait, last)}
		}
		if l.clk.Sleep(l.context(), turnPoll) != nil {
			l.halt = true
			return sessionRow{}, []string{fmt.Sprintf("interrupted while waiting for turn %d", n)}
		}
	}
}

// turnSeen says the turn ended and keeps the list that showed it as the
// folder's baseline for its next turn.
func (l *live) turnSeen(n int, folder, want string, d sessionsDoc, r sessionRow, start time.Time, how string) sessionRow {
	took := l.clk.Now().Sub(start).Round(time.Second)
	if how != "" {
		l.printf("the turn's work is in nestbox's records (%s), and the session is idle after it\n", how)
	}
	l.printf("the turn ended %s after the pause: %s\n", took, r.describe())
	if want != "" && str(r.Address) != want {
		l.printf("it was not the session asked, %s\n", want)
	}
	l.bases[folder] = baselineOf(d, l.clk.Now())
	fmt.Fprintf(l.tell, "      turn %d ended %s after the pause\n", n, took)
	return r
}

// whoFor names the session a folder's turn goes to: the one asked, else
// the folder's only session, else a new one or one of those listed.
func whoFor(folder, want string, now []sessionRow) string {
	switch {
	case want != "":
		for _, r := range now {
			if str(r.Address) == want {
				return "the session " + named(r)
			}
		}
		return "the session " + want
	case len(now) == 0:
		return "a new session of " + folder + " (none is listed now)"
	case len(now) == 1 && str(now[0].Address) != "":
		return "the session " + named(now[0])
	}
	var a []string
	for _, r := range now {
		a = append(a, named(r))
	}
	return "one session of " + folder + " (listed now: " + strings.Join(a, "; ") + ")"
}

// turnFolder is the folder whose session takes turn n.
func turnFolder(n int) string {
	switch {
	case n <= 3:
		return entryName
	case n <= 5, n == 7:
		return workName
	}
	return mailName
}

// pause says, to the person and in the capture, exactly what is needed:
// the session by its address and its title now, and where to find it in
// the Claude app, by its environment, since a session's title can change
// after its first prompt. The first pause lists every prompt: they may be
// given one after another without waiting for the run.
func (l *live) pause(n int, folder, want string, now []sessionRow) {
	var lines []string
	if n == 1 {
		lines = append(lines,
			fmt.Sprintf("The %d prompts, in order. You may give them one after another without waiting for this run: give each", len(turnPrompts)),
			"once the reply to the one before it has appeared in the Claude app (turn 4 reads the message of turn 3, and turn 6",
			"gets the message of turn 5 at its start). The run finds a turn given before its pause in nestbox's records.")
		for i, p := range turnPrompts {
			f := turnFolder(i + 1)
			where := "the same session as turn " + fmt.Sprint(i)
			switch i + 1 {
			case 6:
				where = "the session " + l.mailSession() + ", typed by a person"
			case 1, 4:
				rows := now
				if f != folder {
					rows = nil
					for _, r := range l.bases[f].rows {
						rows = append(rows, r)
					}
					sort.Slice(rows, func(i, j int) bool { return str(rows[i].Address) < str(rows[j].Address) })
				}
				where = whoFor(f, "", rows)
			case 7:
				where = "the same session as turn 5"
			}
			if i+1 == 5 {
				lines = append(lines, "  before 5:")
				lines = append(lines, indented(indented(l.openMailLines()))...)
			}
			lines = append(lines, fmt.Sprintf("  %d. %s/%s, %s:", i+1, l.cfg.HostName, f, where), "     "+p)
		}
	}
	lines = append(lines,
		fmt.Sprintf("PAUSE for turn %d of %d: give %s this one-line prompt, unless you gave it already:", n, len(turnPrompts),
			whoFor(folder, want, now)),
		"prompt: "+turnPrompts[n-1],
		fmt.Sprintf("In the Claude app, find it by the Remote Control environment %s/%s, not by its title: a session's", l.cfg.HostName, folder),
		"title can change after its first prompt.",
	)
	if n == 6 {
		lines = append(lines, "Type it there yourself: "+onlyTheUsers+",", "and the run then says that this was not looked at.")
	}
	lines = append(lines,
		fmt.Sprintf("The run goes on by itself when nestbox shows the turn ended, given now or before; it waits up to %s, reading", l.cfg.TurnWait),
		fmt.Sprintf("nestbox sessions --folder %s --verbose --json every %s.", folder, turnPoll),
	)
	for _, ln := range lines {
		l.printf("%s\n", ln)
		fmt.Fprintf(l.tell, "      %s\n", ln)
	}
}

// named is a session by its address and, when it has one, its title now.
func named(r sessionRow) string {
	s := orNone(str(r.Address))
	if t := str(r.Title); t != "" {
		s += fmt.Sprintf(", titled %q now", t)
	}
	return s
}

// call runs one nestbox command of a turn's checks with the installed copy,
// records it and gives the checks every command gets.
func (l *live) call(terminal bool, args ...string) (Result, []string) {
	s := step{args: args, terminal: terminal}
	r := l.nestbox(l.context(), false, terminal, false, args...)
	l.record(l.commandLine(s), r)
	return r, l.outputProblems(r, terminal, 0)
}

func ended(r Result) bool { return r.Problem == "" && r.Code == 0 }

// pollFor reads until ok says done, up to the command wait.
func (l *live) pollFor(what string, read func() (done bool, seen string)) []string {
	start := l.clk.Now()
	for {
		done, seen := read()
		if done {
			return nil
		}
		if l.clk.Now().Sub(start) >= l.cfg.StepWait {
			return []string{fmt.Sprintf("%s not within %s; last %s", what, l.cfg.StepWait, seen)}
		}
		if l.clk.Sleep(l.context(), statusPoll) != nil {
			return []string{"interrupted while waiting until " + what}
		}
	}
}

// modelProblems: with --model, the session's model names it.
func (l *live) modelProblems(r sessionRow) []string {
	if l.cfg.Model == "" {
		return nil
	}
	want := strings.ToLower(strings.TrimSuffix(l.cfg.Model, "[1m]"))
	if m := str(r.Model); !strings.Contains(strings.ToLower(m), want) {
		return []string{fmt.Sprintf("the session %s ran on model %q, not %s", orNone(str(r.Address)), m, l.cfg.Model)}
	}
	return nil
}

// modelNow: with --model, the session's model as sessions <address> --json
// gives it now names the model; the list may take it a moment later.
func (l *live) modelNow(row sessionRow) []string {
	if l.cfg.Model == "" {
		return nil
	}
	one, out := l.oneSession(row)
	if one.ID == "" {
		return out
	}
	return append(out, l.modelProblems(one)...)
}

// oneSession reads one session by its address (else its id) with sessions
// <address> --json, which reads it now, and records the call.
func (l *live) oneSession(row sessionRow) (sessionRow, []string) {
	key := str(row.Address)
	if key == "" {
		key = row.ID
	}
	r, out := l.call(false, "sessions", key, "--verbose", "--json")
	if !ended(r) {
		return sessionRow{}, out
	}
	d, err := parseSessions(r.Stdout)
	if err != nil || len(d.Sessions) != 1 {
		return sessionRow{}, append(out, fmt.Sprintf("sessions %s --json did not give one session (%v)", key, err))
	}
	return d.Sessions[0], out
}

// --- turn 1

// The session list may take a turn's figures a moment after the turn ended
// (it showed - in CONTEXT one second after the turn's end, when the session's
// own query already gave them): the table's row is read again every lagPoll
// up to listLag.
const (
	listLag = 15 * time.Second
	lagPoll = time.Second
)

func (l *live) turnWhoami() []string {
	row, p := l.waitTurn(1, entryName, l.entrySession, nil)
	if p != nil {
		return p
	}
	l.entrySession = str(row.Address)
	if l.entrySession == "" {
		return []string{"the entry's session that took the turn has no address"}
	}
	out := l.calledTool(row, entryName, l.p.Entry, "whoami")
	one, p := l.oneSession(row)
	if out = append(out, p...); one.ID == "" {
		return append(out, l.contextShown(l.entrySession)...)
	}
	out = append(out, l.modelProblems(one)...)
	out = append(out, l.contextShown(l.entrySession)...)
	path, note := l.transcriptOf(l.p.Entry, one.ID)
	if path == "" {
		return append(out, "the session's transcript was not found: "+note)
	}
	l.printf("the session's transcript: %s%s\n", path, note)
	fig, err := lastContext(path)
	if err != nil {
		return append(out, "the transcript could not be read: "+err.Error())
	}
	l.printf("its last main-thread reply: %d tokens in context (input + cache creation + cache read), model %s, at %s\n",
		fig.Used, orNone(fig.Model), fig.At.Format(time.RFC3339))
	return append(out, contextProblems(one, fig)...)
}

// contextShown: the plain sessions list shows a number in CONTEXT for the
// address, read again until it does, up to listLag; the last read is
// recorded and checked.
func (l *live) contextShown(address string) []string {
	start := l.clk.Now()
	for {
		r := l.nestbox(l.context(), false, false, false, "sessions")
		if ended(r) && contextColumn(r.Stdout, address, l.cfg.HostName) == nil {
			l.printf("sessions showed a number in CONTEXT for %s %s after the first read\n", address,
				l.clk.Now().Sub(start).Round(time.Second))
			break
		}
		if l.clk.Now().Sub(start) >= listLag {
			l.printf("sessions showed no number in CONTEXT for %s within %s\n", address, listLag)
			break
		}
		if l.clk.Sleep(l.context(), lagPoll) != nil {
			break
		}
	}
	r, out := l.call(false, "sessions")
	if ended(r) {
		out = append(out, contextColumn(r.Stdout, address, l.cfg.HostName)...)
	}
	return out
}

// contextCell is a figure as the CONTEXT column shows it: the tokens in use
// with their share of the window, `102k (51.1%)`, or the tokens alone, `45k`,
// when the window is not known.
var contextCell = regexp.MustCompile(`(^|\s)\d+(\.\d+)?[kM]( \(\d+(\.\d+)?%\))?(\s|$)`)

// contextColumn: the plain sessions list's row of the address shows a
// number in CONTEXT. The list names a session of its own host without the host.
func contextColumn(plain, address, host string) []string {
	own := strings.TrimPrefix(address, host+"/")
	for _, ln := range strings.Split(stripEscapes(plain), "\n") {
		if f := strings.Fields(ln); len(f) > 0 && (f[0] == own || f[0] == address) {
			if !contextCell.MatchString(ln) {
				return []string{"sessions shows no number in CONTEXT for " + address + ": " + ln}
			}
			return nil
		}
	}
	return []string{"sessions does not list " + address}
}

// figure is what a transcript's last main-thread model reply says.
type figure struct {
	Used  int64
	Model string
	At    time.Time
}

// contextReadTail is how much of a transcript's end is read, as nestbox
// reads it.
const contextReadTail = 1 << 20

// lastContext reads the last main-thread model reply of a Claude Code
// transcript, as nestbox counts it: the newest assistant record that is not
// a subagent's, with a usage and a real model; its input, cache creation and
// cache read tokens added.
func lastContext(path string) (figure, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return figure{}, err
	}
	if len(b) > contextReadTail {
		b = b[len(b)-contextReadTail:]
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	lines := bytes.Split(b, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		var rec struct {
			Type        string    `json:"type"`
			IsSidechain bool      `json:"isSidechain"`
			Timestamp   time.Time `json:"timestamp"`
			Message     struct {
				Model string `json:"model"`
				Usage *struct {
					Input         int64 `json:"input_tokens"`
					CacheCreation int64 `json:"cache_creation_input_tokens"`
					CacheRead     int64 `json:"cache_read_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
		}
		if len(bytes.TrimSpace(lines[i])) == 0 || json.Unmarshal(lines[i], &rec) != nil {
			continue
		}
		u := rec.Message.Usage
		if rec.Type != "assistant" || rec.IsSidechain || u == nil || rec.Message.Model == "" || rec.Message.Model == "<synthetic>" {
			continue
		}
		return figure{Used: u.Input + u.CacheCreation + u.CacheRead, Model: rec.Message.Model, At: rec.Timestamp}, nil
	}
	return figure{}, errors.New("it holds no main-thread model reply")
}

// contextProblems compares a session's context with its transcript's figure.
func contextProblems(r sessionRow, fig figure) []string {
	c := r.Context
	if c == nil {
		return []string{"sessions --json gives no context for " + orNone(str(r.Address))}
	}
	var out []string
	if c.UsedTokens != fig.Used {
		out = append(out, fmt.Sprintf("context.used_tokens is %d; the transcript's last main-thread reply gives %d", c.UsedTokens, fig.Used))
	}
	if c.WindowTokens == nil || *c.WindowTokens <= 0 {
		out = append(out, "context.window_tokens is not a number")
	}
	if c.WindowSource == "" || c.WindowSource == "unknown" {
		out = append(out, fmt.Sprintf("context.window_source is %q, not a named source", c.WindowSource))
	}
	return out
}

// transcriptOf finds a session's Claude Code transcript under the folder's
// project data: the file named by its id, else the folder's only
// transcript, else its newest (said in the note).
func (l *live) transcriptOf(folder, id string) (path, note string) {
	var dirs []string
	for _, s := range spellings(folder) {
		d := filepath.Join(l.p.ProjectsDir, projectDirName(s))
		if !contains(dirs, d) {
			dirs = append(dirs, d)
		}
	}
	var all []string
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, id+".jsonl")); err == nil {
			return filepath.Join(d, id+".jsonl"), ""
		}
		hits, _ := filepath.Glob(filepath.Join(d, "*.jsonl"))
		all = append(all, hits...)
	}
	switch len(all) {
	case 0:
		return "", "no transcript in " + strings.Join(dirs, " or ")
	case 1:
		return all[0], " (the folder's only transcript; none is named by the id " + id + ")"
	}
	newest, at := "", time.Time{}
	for _, f := range all {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().After(at) {
			newest, at = f, fi.ModTime()
		}
	}
	return newest, fmt.Sprintf(" (the newest of the folder's %d transcripts; none is named by the id %s)", len(all), id)
}

func contains(a []string, s string) bool {
	for _, x := range a {
		if x == s {
			return true
		}
	}
	return false
}

// --- what the session did

// logRecord is the part of a record of nestbox logs --json the run reads:
// the warden times each request, with the session of a session's tool call.
type logRecord struct {
	T       time.Time `json:"t"`
	Op      string    `json:"op"`
	Kind    string    `json:"kind"`
	Session string    `json:"session"`
	Request string    `json:"attr_op"`
}

// requested says whether the logs, one JSON record a line, hold a request
// of op by the session at or after since.
func requested(logs, session, op string, since time.Time) bool {
	for _, ln := range strings.Split(logs, "\n") {
		var r logRecord
		if json.Unmarshal([]byte(ln), &r) != nil {
			continue
		}
		if r.Op == "core.request" && r.Kind == "span" && r.Request == op && r.Session == session && !r.T.Before(since) {
			return true
		}
	}
	return false
}

// calledTool checks, by nestbox's logs, that the session that took the
// turn called the tool since the turn's baseline. When they hold no such request,
// the session's transcript says whether it called the tool at all; a
// session that answered without calling it fails with what it said.
func (l *live) calledTool(row sessionRow, folder, folderPath, tool string) []string {
	mins := int(l.clk.Now().Sub(l.since)/time.Minute) + 2
	r, out := l.call(false, "logs", "--comp", "core", "--folder", folder, "--since", fmt.Sprintf("%dm", mins), "--json")
	if !ended(r) {
		return out
	}
	who := orNone(str(row.Address))
	since := l.since.Format("15:04:05")
	if requested(r.Stdout, row.ID, tool, l.since) {
		l.printf("nestbox's logs hold a %s request by %s (id %s) since %s\n", tool, who, row.ID, since)
		return out
	}
	path, _ := l.transcriptOf(folderPath, row.ID)
	if path != "" {
		if t, err := lastTurn(path); err == nil && t.called(tool) {
			return append(out, fmt.Sprintf("%s called %s, as its transcript shows, but nestbox's logs hold no %s request by it since %s",
				who, tool, tool, since))
		}
	}
	return append(out, fmt.Sprintf("%s answered without calling %s; %s", who, tool, l.saidLine(row, folderPath)))
}

// saidLine is what the session said last, in one line, from its
// transcript.
func (l *live) saidLine(row sessionRow, folderPath string) string {
	path, note := l.transcriptOf(folderPath, row.ID)
	if path == "" {
		return "its last reply could not be read: " + note
	}
	t, err := lastTurn(path)
	switch {
	case err != nil:
		return "its last reply could not be read: " + err.Error()
	case t.Said == "":
		return "it said nothing in its last turn"
	}
	return "it said: " + oneLine(t.Said, saidMax)
}

// saidMax is the most of a session's reply a failure quotes.
const saidMax = 160

// oneLine is a text's first line, cut to max characters.
func oneLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " ..."
	}
	if r := []rune(s); len(r) > max {
		s = string(r[:max]) + "..."
	}
	return s
}

// turnRead is what a transcript's last turn holds: the tools the session
// called after the last prompt and its last text reply.
type turnRead struct {
	Tools []string
	Said  string
	// Outside: the user did not begin it, but another session, a program or Claude Code.
	Outside bool
}

// outsideLeads begin a prompt that another session, an agent or a task gave.
var outsideLeads = []string{"<cross-session-message", "<agent-message", "<task-notification", "Another Claude session sent a message:"}

// fromOutside says whether a prompt of this text is none of the user's by its beginning.
func fromOutside(text string) bool {
	for _, lead := range outsideLeads {
		if strings.HasPrefix(strings.TrimSpace(text), lead) {
			return true
		}
	}
	return false
}

// called says whether the turn called the tool, by the name Claude Code
// gives an MCP tool (mcp__<server>__<tool>) or its own.
func (t turnRead) called(tool string) bool {
	for _, n := range t.Tools {
		if n == tool || strings.HasSuffix(n, "__"+tool) {
			return true
		}
	}
	return false
}

// lastTurn reads the main thread of a transcript from its last prompt (a
// user record with text and no tool result) on.
func lastTurn(path string) (turnRead, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return turnRead{}, err
	}
	if len(b) > contextReadTail {
		b = b[len(b)-contextReadTail:]
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	var t turnRead
	users := false // the user's prompt was read last, and no answer yet
	for _, ln := range bytes.Split(b, []byte{'\n'}) {
		var rec struct {
			Type         string `json:"type"`
			IsSidechain  bool   `json:"isSidechain"`
			IsMeta       bool   `json:"isMeta"`
			PromptSource string `json:"promptSource"`
			Message      struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if len(bytes.TrimSpace(ln)) == 0 || json.Unmarshal(ln, &rec) != nil || rec.IsSidechain {
			continue
		}
		var text string
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Name string `json:"name"`
		}
		if json.Unmarshal(rec.Message.Content, &text) != nil {
			_ = json.Unmarshal(rec.Message.Content, &blocks)
		}
		switch rec.Type {
		case "user":
			prompt, said := text != "", text
			for _, bl := range blocks {
				said += bl.Text
				if bl.Type == "tool_result" {
					prompt = false
					break
				}
				if bl.Type == "text" {
					prompt = true
				}
			}
			if prompt {
				outside := rec.IsMeta || rec.PromptSource == "system" || fromOutside(said)
				// A record of Claude Code's own right after the user's prompt belongs to it.
				t = turnRead{Outside: outside && !users}
				users = !t.Outside
			}
		case "assistant":
			users = false
			if text != "" {
				t.Said = text
			}
			for _, bl := range blocks {
				switch bl.Type {
				case "tool_use":
					t.Tools = append(t.Tools, bl.Name)
				case "text":
					if strings.TrimSpace(bl.Text) != "" {
						t.Said = bl.Text
					}
				}
			}
		}
	}
	return t, nil
}

// --- turn 2

// changeRow is one change as changes --json gives it.
type changeRow struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Folder      string    `json:"folder"`
	State       string    `json:"state"`
	What        string    `json:"what"`
	AskedBy     string    `json:"asked_by"`
	ConfirmedBy string    `json:"confirmed_by"`
	CreatedAt   time.Time `json:"created_at"`
}

type changesDoc struct {
	Changes []changeRow `json:"rows"`
}

func parseChanges(s string) (changesDoc, error) {
	var d changesDoc
	err := json.Unmarshal([]byte(s), &d)
	return d, err
}

// pendingProbe: the pending changes are one, of the probe's key, from the
// session asked.
func pendingProbe(d changesDoc, from string) (changeRow, []string) {
	var pending []changeRow
	for _, c := range d.Changes {
		if c.State == "pending" {
			pending = append(pending, c)
		}
	}
	if len(pending) != 1 {
		return changeRow{}, []string{fmt.Sprintf("changes lists %d pending changes, not one", len(pending))}
	}
	c := pending[0]
	if !strings.Contains(c.What, probeKey) {
		return c, []string{fmt.Sprintf("the pending change %s is not of %s: %s", c.ID, probeKey, c.What)}
	}
	if c.AskedBy != from {
		return c, []string{fmt.Sprintf("the pending change %s is from %s, not the session %s", c.ID, orNone(c.AskedBy), from)}
	}
	return c, nil
}

// appliedBy: the change of the id is applied and was confirmed at a terminal.
func appliedBy(d changesDoc, id string) (state string, problems []string) {
	for _, c := range d.Changes {
		if c.ID != id {
			continue
		}
		if c.State != "applied" {
			return c.State, []string{fmt.Sprintf("the change %s is %s, not applied", id, c.State)}
		}
		if c.ConfirmedBy != "terminal" {
			return c.State, []string{fmt.Sprintf("the change %s was confirmed by %q, not the terminal", id, c.ConfirmedBy)}
		}
		return c.State, nil
	}
	return "not listed", []string{"changes --all does not list the change " + id}
}

// settingsDoc is the part of settings --json the run reads.
type settingsDoc struct {
	Nestbox []struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	} `json:"nestbox"`
}

// settingValue is a host setting's value as settings --json gives it, as JSON.
func settingValue(s, key string) (string, bool) {
	var d settingsDoc
	if json.Unmarshal([]byte(s), &d) != nil {
		return "", false
	}
	for _, v := range d.Nestbox {
		if v.Key == key {
			return string(v.Value), true
		}
	}
	return "", false
}

// probeIs checks the probe's item is (or is not) in the setting.
func probeIs(settingsJSON string, want bool) []string {
	v, ok := settingValue(settingsJSON, probeKey)
	if !ok {
		return []string{"settings --json does not give " + probeKey}
	}
	if strings.Contains(v, probeItem) != want {
		if want {
			return []string{fmt.Sprintf("%s is %s, without %s", probeKey, v, probeItem)}
		}
		return []string{fmt.Sprintf("%s is %s, still with %s", probeKey, v, probeItem)}
	}
	return nil
}

// readProbe waits until settings --json shows the probe's item in (or out
// of) the setting, then records one read and checks it.
func (l *live) readProbe(want bool) []string {
	out := l.pollFor(fmt.Sprintf("%s holds %s: %v", probeKey, probeItem, want), func() (bool, string) {
		r := l.nestbox(l.context(), false, false, false, "settings", "--json")
		if !ended(r) {
			return false, "settings --json did not answer"
		}
		v, _ := settingValue(r.Stdout, probeKey)
		return probeIs(r.Stdout, want) == nil, "value " + orNone(v)
	})
	r, p := l.call(false, "settings", "--json")
	out = append(out, p...)
	if ended(r) {
		out = append(out, probeIs(r.Stdout, want)...)
	}
	return out
}

func (l *live) turnPropose() []string {
	row, p := l.waitTurn(2, entryName, l.entrySession, func(l *live) (string, time.Time, string, bool) {
		r := l.nestbox(l.context(), false, false, false, "changes", "--json")
		d, err := parseChanges(r.Stdout)
		if !ended(r) || err != nil {
			return "", time.Time{}, "", false
		}
		c, p := pendingProbe(d, l.entrySession)
		if c.ID == "" || p != nil {
			return "", time.Time{}, "no pending change of " + probeKey + " from " + orNone(l.entrySession), false
		}
		return c.AskedBy, c.CreatedAt, "the change " + c.ID + " proposed", true
	})
	if p != nil {
		return p
	}
	var out []string
	r, p := l.call(false, "changes", "--json")
	out = append(out, p...)
	if !ended(r) {
		return out
	}
	d, err := parseChanges(r.Stdout)
	if err != nil {
		return append(out, "changes --json did not read: "+err.Error())
	}
	c, p := pendingProbe(d, l.entrySession)
	if out = append(out, p...); c.ID == "" {
		return append(out, l.saidLine(row, l.p.Entry))
	}
	l.printf("the change proposed: %s, from %s: %s\n", c.ID, orNone(c.AskedBy), c.What)
	r, p = l.call(false, "changes")
	if out = append(out, p...); ended(r) && !strings.Contains(stripEscapes(r.Stdout), c.ID) {
		out = append(out, "changes does not list "+c.ID)
	}
	r, p = l.call(true, "changes", "confirm", c.ID)
	if out = append(out, p...); ended(r) && r.Answered == 0 {
		out = append(out, "changes confirm asked no question")
	}
	out = append(out, l.pollFor("the change "+c.ID+" is applied", func() (bool, string) {
		r := l.nestbox(l.context(), false, false, false, "changes", "--all", "--json")
		if !ended(r) {
			return false, "changes --all --json did not answer"
		}
		d, _ := parseChanges(r.Stdout)
		state, p := appliedBy(d, c.ID)
		return p == nil, "state " + state
	})...)
	r, p = l.call(false, "changes", "--all", "--json")
	if out = append(out, p...); ended(r) {
		d, _ := parseChanges(r.Stdout)
		_, p := appliedBy(d, c.ID)
		out = append(out, p...)
	}
	r, p = l.call(false, "changes", "--all")
	if out = append(out, p...); ended(r) && !strings.Contains(stripEscapes(r.Stdout), c.ID) {
		out = append(out, "changes --all does not list "+c.ID)
	}
	out = append(out, l.readProbe(true)...)
	r, p = l.call(false, "settings")
	if out = append(out, p...); ended(r) && !strings.Contains(stripEscapes(r.Stdout), probeItem) {
		out = append(out, "settings does not show "+probeKey+" with "+probeItem)
	}
	r, p = l.call(true, "settings", "set", probeKey, "[]")
	if out = append(out, p...); ended(r) && r.Answered == 0 {
		out = append(out, "settings set asked no question")
	}
	return append(out, l.readProbe(false)...)
}

// --- turns 3 and 4

// messageRow is one message as inbox --json gives it.
type messageRow struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	State   string `json:"state"`
	From    string `json:"from"`
	To      string `json:"to"`
	Text    string `json:"excerpt"` // its first words, which hold each text of the run whole
	ReplyTo string `json:"reply_to"`
	// CreatedAt is when it was written.
	CreatedAt time.Time `json:"created_at"`
	// Session is the address of the session that has it, ChangedAt since when its state
	// is as it is, which comes with --verbose.
	Session   string    `json:"session"`
	ChangedAt time.Time `json:"state_changed_at"`
	Next      *nextStep `json:"next"`
}

// waits says whether nobody has the message yet. One for a folder has no session that is
// certain for it, so it is unclaimed until a session asks for it.
func (m messageRow) waits() bool { return m.State == "unread" || m.State == "unclaimed" }

// had says whether the session was given the message, at or after since.
func (m messageRow) had(session string, since time.Time) bool {
	return (m.State == "read" || m.State == "answered") && m.Session != "" && (session == "" || m.Session == session) && !m.ChangedAt.Before(since)
}

type inboxDoc struct {
	Messages []messageRow `json:"rows"`
}

func parseInbox(s string) (inboxDoc, error) {
	var d inboxDoc
	err := json.Unmarshal([]byte(s), &d)
	return d, err
}

// pingOf: the folder's inbox holds one message of the ping's text, waiting
// (or already read by a session: turn 4 was given before this check), from
// the entry's session.
func pingOf(d inboxDoc, from string) (messageRow, []string) {
	var hits []messageRow
	for _, m := range d.Messages {
		if m.Text == pingText {
			hits = append(hits, m)
		}
	}
	if len(hits) != 1 {
		return messageRow{}, []string{fmt.Sprintf("the inbox of %s holds %d messages %s, not one", workName, len(hits), pingText)}
	}
	m := hits[0]
	var out []string
	if !m.waits() && !readEarly(m) {
		out = append(out, fmt.Sprintf("the message %s is %s, not one that waits", m.ID, m.State))
	}
	if m.From != from {
		out = append(out, fmt.Sprintf("the message %s is from %s, not %s", m.ID, orNone(m.From), from))
	}
	return m, out
}

// replyOf: the ping waits no longer and a reply of the pong's text from
// a session of the added folder is linked to it.
func replyOf(d inboxDoc, pingID, host string) []string {
	var out []string
	var ping *messageRow
	var replies []messageRow
	for i, m := range d.Messages {
		if m.ID == pingID {
			ping = &d.Messages[i]
		}
		if m.ReplyTo == pingID && pingID != "" {
			replies = append(replies, m)
		}
	}
	switch {
	case ping == nil:
		out = append(out, "inbox --all does not list the message "+orNone(pingID))
	case ping.waits():
		out = append(out, "the message "+pingID+" is still "+ping.State)
	}
	if len(replies) != 1 {
		return append(out, fmt.Sprintf("inbox --all lists %d replies to %s, not one", len(replies), orNone(pingID)))
	}
	r := replies[0]
	if !strings.Contains(r.Text, pongText) {
		out = append(out, fmt.Sprintf("the reply %s says %q, not %s", r.ID, r.Text, pongText))
	}
	if !strings.HasPrefix(r.From, host+"/"+workName+"/") {
		out = append(out, fmt.Sprintf("the reply %s is from %s, not a session of %s", r.ID, orNone(r.From), workName))
	}
	return out
}

func (l *live) turnSend() []string {
	row, p := l.waitTurn(3, entryName, l.entrySession, l.messageFound([]string{"inbox", "--folder", workName, "--all", "--verbose", "--json"},
		func(m messageRow) bool { return m.Text == pingText && m.From == l.entrySession }, pingText+" from "+orNone(l.entrySession)))
	if p != nil {
		return p
	}
	r, out := l.call(false, "inbox", "--folder", workName, "--all", "--verbose", "--json")
	if !ended(r) {
		return out
	}
	d, err := parseInbox(r.Stdout)
	if err != nil {
		return append(out, "inbox --json did not read: "+err.Error())
	}
	m, p := pingOf(d, l.entrySession)
	if out = append(out, p...); m.ID == "" {
		return append(out, l.saidLine(row, l.p.Entry))
	}
	l.pingID = m.ID
	l.sayReadEarly(m)
	r, p = l.call(false, "inbox", "--folder", workName, "--all")
	if out = append(out, p...); ended(r) && m.ID != "" && !strings.Contains(stripEscapes(r.Stdout), m.ID) {
		out = append(out, "inbox --folder "+workName+" --all does not list "+m.ID)
	}
	return out
}

func (l *live) turnReply() []string {
	row, p := l.waitTurn(4, workName, "", l.messageFound([]string{"inbox", "--all", "--verbose", "--json"}, func(m messageRow) bool {
		return l.pingID != "" && m.ReplyTo == l.pingID && strings.HasPrefix(m.From, l.cfg.HostName+"/"+workName+"/")
	}, "a reply to "+orNone(l.pingID)+" from a session of "+workName))
	if p != nil {
		return p
	}
	l.workSession = str(row.Address)
	out := l.modelNow(row)
	r, p := l.call(false, "inbox", "--all", "--verbose", "--json")
	if out = append(out, p...); !ended(r) {
		return out
	}
	d, err := parseInbox(r.Stdout)
	if err != nil {
		return append(out, "inbox --all --verbose --json did not read: "+err.Error())
	}
	p = replyOf(d, l.pingID, l.cfg.HostName)
	if out = append(out, p...); len(p) > 0 {
		out = append(out, l.saidLine(row, l.p.Work))
	}
	r, p = l.call(false, "inbox", "--all")
	if out = append(out, p...); ended(r) && l.pingID != "" && !strings.Contains(stripEscapes(r.Stdout), l.pingID) {
		out = append(out, "inbox --all does not list "+l.pingID)
	}
	return out
}

// messageFound is the outcome of a turn that writes a message: the message
// the list of args gives that match takes is there; its sender is the
// session that did it, its writing the time.
func (l *live) messageFound(args []string, match func(messageRow) bool, what string) outcome {
	return func(l *live) (string, time.Time, string, bool) {
		r := l.nestbox(l.context(), false, false, false, args...)
		d, err := parseInbox(r.Stdout)
		if !ended(r) || err != nil {
			return "", time.Time{}, "", false
		}
		for _, m := range d.Messages {
			if match(m) {
				return m.From, m.CreatedAt, "the message " + m.ID + " written", true
			}
		}
		return "", time.Time{}, "no message " + what, false
	}
}

// --- the model setting

// validModel is the form of a model name the run writes.
var validModel = regexp.MustCompile(`^[A-Za-z0-9._\[\]-]{1,100}$`)

// modelFiles are the settings files the run writes the model into: the
// shared Claude Code settings of the entry's folder and of the added
// folders whose sessions take turns.
func (l *live) modelFiles() []string {
	f := []string{filepath.Join(l.p.Entry, ".claude", "settings.json"), l.workSettings()}
	if l.cfg.Turns {
		f = append(f, filepath.Join(l.p.Mail, ".claude", "settings.json"))
	}
	return f
}

// workSettings is the work folder's shared Claude Code settings file: it
// names the memory folder the backup steps use, and the model when given.
func (l *live) workSettings() string { return filepath.Join(l.p.Work, ".claude", "settings.json") }

// settingsText is a settings file of the run's: the model when given, and
// for the work folder its memory folder.
func (l *live) settingsText(file string) string {
	var members []string
	if l.cfg.Model != "" {
		members = append(members, fmt.Sprintf("  \"model\": %q", l.cfg.Model))
	}
	if file == l.workSettings() {
		members = append(members, fmt.Sprintf("  \"autoMemoryDirectory\": %q", realPath(l.p.Memory)))
	}
	return "{\n" + strings.Join(members, ",\n") + "\n}\n"
}

// flatJSON is a small JSON object of the run's on one line.
func flatJSON(text string) string {
	s := strings.Join(strings.Fields(text), " ")
	return strings.ReplaceAll(strings.ReplaceAll(s, "{ ", "{"), " }", "}")
}

// writeFolderFiles writes, before install, the work folder's settings file
// and the probe file in its memory folder, and with --model the model into
// the other folders' own settings file. The entry's folder is made for it:
// install takes a folder that is there as one it did not create, so
// uninstall --purge leaves the folder and this file and the clean-up removes
// them with the run folder.
func (l *live) writeFolderFiles() []string {
	files := []string{l.workSettings()}
	if l.cfg.Model != "" {
		files = l.modelFiles()
	}
	for _, f := range files {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			return []string{"making " + filepath.Dir(f) + ": " + err.Error()}
		}
		text := l.settingsText(f)
		if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
			return []string{"writing " + f + ": " + err.Error()}
		}
		l.printf("wrote %s: %s\n", f, flatJSON(text))
	}
	if err := os.WriteFile(l.p.Probe, []byte(probeText(l.p.Root)), 0o600); err != nil {
		return []string{"writing " + l.p.Probe + ": " + err.Error()}
	}
	l.printf("wrote %s\n", l.p.Probe)
	return nil
}

// entryLeft says what is left of the entry's folder after uninstall
// --purge: nothing; with --model, the folder holding only the run's own
// settings file.
func (l *live) entryLeft(phrase string) []string {
	if _, err := os.Lstat(l.p.Entry); err != nil {
		return nil
	}
	if l.cfg.Model == "" {
		return []string{l.p.Entry + " " + phrase}
	}
	var extra []string
	_ = filepath.WalkDir(l.p.Entry, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		switch rel, _ := filepath.Rel(l.p.Entry, path); rel {
		case ".", ".claude", filepath.Join(".claude", "settings.json"):
			return nil
		}
		extra = append(extra, path)
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	if len(extra) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%s holds more than the run's own .claude/settings.json: %s", l.p.Entry, strings.Join(extra, ", "))}
}
