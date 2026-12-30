package main

// A message that comes in without anybody's prompt, for the turn steps: the work folder's
// delivery list has a message of the extension begin a turn, as it arrives, in the session
// that took the folder's turns before. Nobody gives a prompt; the turn spends usage.

import (
	"fmt"
	"strings"
	"time"
)

const (
	arriveText, arriveID = "live-check-arrival", "notice-3"
	// arrives is the delivery list, for the session given.
	arrives = `[{from = "` + extAddress + `", way = "automatic", session = "%s"}]`
)

func (l *live) arriveStep() step {
	set := l.p.Bin + " settings set folder.deliver "
	return step{name: "a message comes in by itself", action: (*live).messageArrives,
		plan: []string{
			set + shellQuote(fmt.Sprintf(arrives, workName+"/<the session of turn 4>")) + " --folder " + workName + "  [terminal, yes typed]",
			l.p.Bin + " " + join(extSend(arriveID, arriveText)),
			fmt.Sprintf("wait: %s inbox --all --verbose --json every %s, up to %s, until the message is read", l.p.Bin, turnPoll, l.cfg.TurnWait),
			"  by that session: nobody gives a prompt",
			"wait until the session is idle again",
			set + "--remove --folder " + workName + "  [terminal, yes typed], whatever was found",
		}}
}

func (l *live) messageArrives() []string {
	session, ok := strings.CutPrefix(l.workSession, l.cfg.HostName+"/")
	if !ok {
		return []string{"the session of turn 4 is not known, so no message can be sent to it"}
	}
	r, out := l.call(true, "settings", "set", "folder.deliver", fmt.Sprintf(arrives, session), "--folder", workName)
	if !ended(r) {
		return out
	}
	defer func() {
		l.checkedBack(l.call(true, "settings", "set", "folder.deliver", "--remove", "--folder", workName))
	}()
	r, p := l.call(false, extSend(arriveID, arriveText)...)
	if out = append(out, p...); !ended(r) {
		return out
	}
	sent := l.clk.Now()
	seen := "the message is not listed"
	for {
		d, _ := parseInbox(l.nestbox(l.context(), false, false, false, "inbox", "--all", "--verbose", "--json").Stdout)
		for _, m := range d.Messages {
			if m.Text != arriveText {
				continue
			}
			seen = fmt.Sprintf("the message %s is %s, next %s", m.ID, m.State, orNone(m.next()))
			if m.had(l.workSession, earliest(m, m.CreatedAt)) {
				l.printf("the message %s came in by itself %s after it was sent\n", m.ID, l.clk.Now().Sub(sent).Round(time.Second))
				return append(out, l.idleAgain()...)
			}
		}
		if l.clk.Now().Sub(sent) >= l.cfg.TurnWait {
			return append(out, fmt.Sprintf("the message did not come into %s within %s; last: %s", l.workSession, l.cfg.TurnWait, seen))
		}
		if l.clk.Sleep(l.context(), turnPoll) != nil {
			return append(out, "interrupted while waiting for the message")
		}
	}
}

// checkedBack notes what went wrong in taking the list out again.
func (l *live) checkedBack(_ Result, problems []string) {
	for _, p := range problems {
		l.failf("a message comes in by itself: the delivery list was not taken out: %s", p)
	}
}

// idleAgain waits until the session's turn is over: what follows stops its service.
func (l *live) idleAgain() []string {
	return l.pollFor(l.workSession+" is idle again", func() (bool, string) {
		d, problem := l.sessionsOf(workName)
		for _, r := range d.Sessions {
			if str(r.Address) == l.workSession {
				return r.Activity == "idle", r.describe()
			}
		}
		return false, orNone(problem)
	})
}
