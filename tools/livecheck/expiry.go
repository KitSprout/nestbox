package main

// A folder added with an expiry: its expiry is shown after the add, and
// once it passes nestbox removes the folder from the list by itself (the
// warden compares expiries with its clock every minute and acts when the
// folder is idle), records a folder_expired event and deletes nothing on
// disk.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// expiryRecheck is how often the warden compares expiries with its clock.
const expiryRecheck = time.Minute

// expiryMargin is how far the expiry the list gives may lie from the one
// the add asked for, beyond the add's own duration.
const expiryMargin = 5 * time.Second

// addExpiring adds the expiring folder, without the question.
func (l *live) addExpiring() step {
	return step{name: "add " + expireName + " with an expiry",
		args:     []string{"add", l.p.Expire, "--expires", spanArg(l.cfg.ExpireIn), "--expire-action", "remove", "--yes"},
		terminal: true, long: true, check: (*live).afterExpiringAdd}
}

// spanArg is a duration as the add takes it: whole minutes as "3m".
func spanArg(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}

// afterExpiringAdd: nothing was asked and the change says so, the folder is
// online, and the folder list and the status give its expiry, a removal at the
// time the add asked for.
func (l *live) afterExpiringAdd(r Result) []string {
	l.expireAdded = r.Started.Add(r.Took)
	out := unaskedProblems(r)
	out = append(out, l.waitState(expireName, "online")...)
	res, p := l.call(false, "changes", "--all", "--json")
	if out = append(out, p...); ended(res) {
		d, _ := parseChanges(res.Stdout)
		out = append(out, addedByYes(d)...)
	}
	res, p = l.call(false, "folders", "--json")
	if out = append(out, p...); ended(res) {
		d, err := parseFolders(res.Stdout)
		f, ok := d.find(expireName)
		switch {
		case err != nil:
			out = append(out, "folders --json did not read: "+err.Error())
		case !ok:
			out = append(out, "folders --json does not list "+expireName)
		default:
			out = append(out, expiryProblems(f, r, l.cfg.ExpireIn)...)
			if f.Expires != nil {
				l.expireAt = f.Expires.At
				l.printf("%s expires at %s\n", expireName, f.Expires.At.Local().Format("2006-01-02 15:04:05 -0700"))
			}
		}
	}
	res, p = l.call(false, "folders")
	if out = append(out, p...); ended(res) {
		out = append(out, rowWith(res.Stdout, expireName, "remove", "folders")...)
	}
	d, _, ok := l.status(l.context())
	if !ok {
		out = append(out, "status --json did not answer")
	} else if exp := statusExpiry(d, expireName); exp == nil || exp["action"] != "remove" {
		out = append(out, fmt.Sprintf("status --json gives %s the expiry %v, not a removal", expireName, exp))
	}
	res, p = l.call(false, "status", "-v")
	if out = append(out, p...); ended(res) && !strings.Contains(stripEscapes(res.Stdout), expireName) {
		out = append(out, "status -v does not name "+expireName)
	}
	return out
}

// unaskedProblems: an add with --yes asks nothing and says all the same what
// it adds and trusts.
func unaskedProblems(r Result) []string {
	var out []string
	text := strings.Join(strings.Fields(stripEscapes(r.Stdout)), " ")
	if r.Answered > 0 || strings.Contains(text, "[y/N]") {
		out = append(out, "add --yes asked a question")
	}
	for _, want := range []string{" as " + expireName + " and start its service. It is removed when idle at ", "This trusts the folder and everything under it"} {
		if !strings.Contains(text, want) {
			out = append(out, fmt.Sprintf("add --yes does not print %q", want))
		}
	}
	return out
}

// addedByYes: the add's change is applied, and confirmed by --yes at the
// terminal.
func addedByYes(d changesDoc) []string {
	for _, c := range d.Changes {
		if c.Kind != "folder_add" || c.Folder != expireName {
			continue
		}
		if c.State != "applied" || !strings.HasPrefix(c.ConfirmedBy, "terminal") || !strings.Contains(c.ConfirmedBy, "--yes") {
			return []string{fmt.Sprintf("the add of %s is %s, confirmed by %s; expected applied, by --yes at the terminal", expireName, c.State, orNone(c.ConfirmedBy))}
		}
		return nil
	}
	return []string{"changes --all --json records no add of " + expireName}
}

// expiryProblems: the folder's expiry is a removal at the time the add
// asked for (its duration counted from some moment while the add ran).
func expiryProblems(f folderRow, r Result, in time.Duration) []string {
	if f.Expires == nil {
		return []string{"folders --json gives " + f.Short + " no expiry"}
	}
	var out []string
	if f.Expires.Action != "remove" {
		out = append(out, fmt.Sprintf("the expiry of %s is %q, not remove", f.Short, f.Expires.Action))
	}
	early, late := r.Started.Add(in).Add(-expiryMargin), r.Started.Add(r.Took).Add(in).Add(expiryMargin)
	if at := f.Expires.At; at.Before(early) || at.After(late) {
		out = append(out, fmt.Sprintf("the expiry of %s is at %s, not %s after the add (between %s and %s)", f.Short,
			at.Format(time.RFC3339), in, early.Format(time.RFC3339), late.Format(time.RFC3339)))
	}
	return out
}

// statusExpiry is a folder's expires member in status --json.
func statusExpiry(d statusDoc, short string) map[string]any {
	for _, f := range d.Folders {
		if f["folder"] == short {
			m, _ := f["expires"].(map[string]any)
			return m
		}
	}
	return nil
}

// rowWith: the plain list's row of the name holds the word.
func rowWith(plain, name, word, what string) []string {
	for _, ln := range strings.Split(stripEscapes(plain), "\n") {
		if f := strings.Fields(ln); len(f) > 0 && f[0] == name {
			if !strings.Contains(ln, word) {
				return []string{fmt.Sprintf("%s shows %s without %s: %s", what, name, word, ln)}
			}
			return nil
		}
	}
	return []string{what + " does not list " + name}
}

// expiryStep waits for the expiry to be carried out and checks its result.
func (l *live) expiryStep() step {
	return step{name: "the expiry of " + expireName + " passes", action: (*live).expiryPassed,
		plan: []string{
			fmt.Sprintf("wait until %s status --verbose --json no longer lists %s: up to the expiry, plus %s (the warden's", l.p.Bin, expireName, expiryRecheck),
			"  check of expiries), plus the online wait (it acts once the folder is idle and its service has stopped)",
			"check: " + l.p.Bin + " events --all --json holds folder_expired for " + expireName,
			"check: " + l.p.Bin + " folders --json no longer lists it; " + l.p.Expire + " is still on disk",
		}}
}

// expiryPassed waits until the folder is gone from the list, then checks
// the event and that nothing on disk went.
func (l *live) expiryPassed() []string {
	at := l.expireAt
	if at.IsZero() {
		if l.expireAdded.IsZero() {
			return []string{"the expiring folder was not added, so there is no expiry to wait for"}
		}
		at = l.expireAdded.Add(l.cfg.ExpireIn)
	}
	limit := at.Add(expiryRecheck).Add(l.cfg.OnlineWait)
	l.printf("waiting until %s is not listed, up to %s\n", expireName, limit.Local().Format("15:04:05"))
	last := "no answer"
	for {
		d, r, ok := l.status(l.context())
		if ok {
			if last = d.folderState(expireName); last == "" {
				break
			}
		} else if r.Problem != "" {
			last = "no answer: " + r.Problem
		}
		if !l.clk.Now().Before(limit) {
			return []string{fmt.Sprintf("%s was still listed (%s) %s after its expiry at %s", expireName, orNotListed(last),
				l.clk.Now().Sub(at).Round(time.Second), at.Local().Format("15:04:05"))}
		}
		if l.clk.Sleep(l.context(), statusPoll) != nil {
			return []string{"interrupted while waiting for the expiry of " + expireName}
		}
	}
	l.printf("%s was gone %s after its expiry time\n", expireName, l.clk.Now().Sub(at).Round(time.Second))
	var out []string
	r, p := l.call(false, "events", "--all", "--json")
	if out = append(out, p...); ended(r) {
		var d struct {
			Rows []eventRow `json:"rows"`
		}
		if err := json.Unmarshal([]byte(r.Stdout), &d); err != nil {
			out = append(out, "events --all --json did not read: "+err.Error())
		} else if !hasEvent(d.Rows, "folder_expired", expireName) {
			out = append(out, "events --all --json holds no folder_expired for "+expireName)
		}
	}
	r, p = l.call(false, "folders", "--json")
	if out = append(out, p...); ended(r) {
		if d, err := parseFolders(r.Stdout); err == nil {
			if _, ok := d.find(expireName); ok {
				out = append(out, "folders --json still lists "+expireName)
			}
		}
	}
	if fi, err := os.Stat(l.p.Expire); err != nil || !fi.IsDir() {
		out = append(out, l.p.Expire+" is gone from disk; an expiry deletes nothing there")
	}
	return out
}

func hasEvent(events []eventRow, code, folder string) bool {
	for _, e := range events {
		if e.Code == code && e.Folder == folder {
			return true
		}
	}
	return false
}
