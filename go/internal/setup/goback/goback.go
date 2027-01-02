// Package goback finds how a host goes back to an earlier version of nestbox:
// whether its stored data stays or a kept copy of it takes its place, whether the
// user is asked first and with which words, or why it cannot be. It reads and
// changes nothing itself: what it goes by is given to it.
package goback

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
	"nestbox/internal/textfmt"
)

// Codes of a way back that is refused.
const (
	CodeDataTooNew  = "data_too_new" // no version of the data on this host is one that the version reads
	CodeCheckFailed = "check_failed" // it cannot be told which copy to take
)

// byHandSince is the first version that has the setting plugin.by_hand.
const byHandSince = "0.5.0"

// Form is one long-kept format of the stored data on this host.
type Form struct {
	Name string
	Have int // the form it has here
	// InCopy: it goes back with a copy that is put back, since the copy holds it, or
	// goes with it, as the copy's own list. Any other stays as it is.
	InCopy bool
}

// Copy is one kept copy of the stored data as it was before a conversion.
type Copy struct {
	Name string // by its time
	// List is nil for a copy that was never finished, which counts for nothing,
	// and for one whose list could not be read, for the reason Err.
	List *switchlog.List
	Err  error
}

// In is what the choice goes by.
type In struct {
	From string // the version in place
	// To is what the earlier version says of itself.
	To releases.Info
	// Forms are the formats that are there on this host. One whose form cannot be read
	// is a refusal of whoever looked, as at any install.
	Forms  []Form
	Copies []Copy
	// InUse are the versions that the host runs now. An extension that runs in a
	// folder of the user's is there with the version "", since a copy names none of it.
	InUse switchlog.Versions
	// Releases are those known, for a refusal to name the ones that read the data.
	Releases []releases.Info
	Zone     *time.Location // of the times that are named; nil for the host's
}

// Moved is a version that changes with the data; From or To is "" where there is
// none.
type Moved struct{ Name, From, To string }

// Way is a way back that can be gone.
type Way struct {
	From, To string
	Copy     *Copy // the copy that takes the data's place; nil: the data stays
	Claude   Moved // the zero value where Claude Code stays
	// Extensions are those of another version in the copy, by name.
	Extensions []Moved
	// Added are the extensions installed since the copy was made, which it does not
	// name, and Removed those it names that have been removed since.
	Added, Removed []Moved
	// Check are the versions of the extensions that the earlier version has to be asked
	// about, by name: those it would run, and each in a folder of the user's, of which
	// it is not known whether the copy has it.
	Check map[string]string

	zone *time.Location
}

// RefusedError is why there is no way back.
type RefusedError struct {
	Code   string
	Reason string
	// ReadBy are the releases known that read the data as it is, the lowest first; the
	// version in place is always one.
	ReadBy []string
}

func (e *RefusedError) Error() string { return e.Reason }

// Find finds the way back, or a RefusedError. The data stays where the earlier
// version reads every form of it. Else the newest copy that it reads takes its
// place.
func Find(in In) (*Way, error) {
	w := &Way{From: in.From, To: in.To.Version, Check: maps.Clone(in.InUse.Extensions), zone: in.Zone}
	var above []Form
	for _, f := range in.Forms {
		if tooNew(in.To, f.Name, f.Have) {
			above = append(above, f)
		}
	}
	if len(above) == 0 {
		return w, nil
	}
	var stays []Form
	for _, f := range above {
		if !f.InCopy {
			stays = append(stays, f)
		}
	}
	if len(stays) > 0 {
		return nil, in.tooNew(stays, "no saved copy holds that")
	}
	c, err := in.copy(above)
	if err != nil {
		return nil, err
	}
	w.goesTo(c, in.InUse)
	return w, nil
}

// tooNew says whether a form of a format is above what the version reads. A format
// that it does not name is one it does not use.
func tooNew(to releases.Info, format string, form int) bool {
	reads, uses := to.Reads[format]
	return uses && form > reads
}

// copy is the newest copy that the earlier version reads.
func (in In) copy(above []Form) (*Copy, error) {
	copies := slices.Clone(in.Copies)
	slices.SortStableFunc(copies, func(a, b Copy) int { return cmp.Compare(b.Name, a.Name) })
	var why []string
	for _, c := range copies {
		no := in.unfit(c.List)
		switch {
		case c.Err != nil:
			// An older one would lose more than may have to be lost.
			return nil, &RefusedError{Code: CodeCheckFailed, ReadBy: in.readBy(),
				Reason: "the stored data has to go back to a saved copy, and it cannot be told which one, since the list of one cannot be read: " + c.Err.Error()}
		case c.List == nil:
		case no == "":
			return &c, nil
		default:
			why = append(why, fmt.Sprintf("that of %s is of nestbox %s, %s", textfmt.Time(c.List.At.Time, in.Zone), c.List.Versions.Nestbox, no))
		}
	}
	if len(why) == 0 {
		return nil, in.tooNew(above, "there is no saved copy of an earlier form")
	}
	return nil, in.tooNew(above, "no saved copy fits it: "+strings.Join(why, "; "))
}

// unfit says why the earlier version does not read the copy as it is, "" where it
// does: a form of it is above what the version reads, or is one that the version
// would have to convert first, which a way back does not do. A copy that says of no
// form what it is fits none.
func (in In) unfit(l *switchlog.List) string {
	if l == nil {
		return ""
	}
	if len(l.Formats) == 0 {
		return "and does not say in which form its data is"
	}
	lower := false
	for name, form := range l.Formats {
		if tooNew(in.To, name, form) {
			return "in a later form too"
		}
		lower = lower || form < in.To.Reads[name]
	}
	by := l.Versions.Nestbox
	if !lower || by == in.To.Version || releases.ValidVersion(by) && releases.Compare(by, in.To.MinimumCompatible) >= 0 {
		return ""
	}
	const why = "in an earlier form, which would have to be converted"
	if !releases.ValidVersion(by) {
		return why
	}
	return why + " (install " + by + " first, then update)"
}

// goesTo has the data go back to the copy c.
func (w *Way) goesTo(c *Copy, now switchlog.Versions) {
	then := c.List.Versions
	w.Copy, w.Check = c, map[string]string{} // none is not all
	maps.Copy(w.Check, then.Extensions)
	if then.ClaudeCode != "" && then.ClaudeCode != now.ClaudeCode {
		w.Claude = Moved{"Claude Code", now.ClaudeCode, then.ClaudeCode}
	}
	for _, name := range slices.Sorted(maps.Keys(then.Extensions)) {
		switch v, there := now.Extensions[name]; {
		case !there:
			w.Removed = append(w.Removed, Moved{Name: name, To: then.Extensions[name]})
			delete(w.Check, name) // its files went with it
		case v != then.Extensions[name]:
			w.Extensions = append(w.Extensions, Moved{name, v, then.Extensions[name]})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(now.Extensions)) {
		_, there := then.Extensions[name]
		switch v := now.Extensions[name]; {
		case there:
		case v == "":
			w.Check[name] = ""
		default:
			w.Added = append(w.Added, Moved{Name: name, From: v})
		}
	}
}

// tooNew is the refusal for the forms above, with what is wrong with the copies.
func (in In) tooNew(above []Form, copies string) *RefusedError {
	forms := make([]string, len(above))
	for i, f := range above {
		forms[i] = fmt.Sprintf("%s %d, it reads %d", f.Name, f.Have, in.To.Reads[f.Name])
	}
	by := in.readBy()
	who := "nestbox " + by[0] + " reads it"
	if last := len(by) - 1; last > 0 {
		who = "nestbox " + by[0] + " to " + by[last] + " read it"
	}
	return &RefusedError{Code: CodeDataTooNew, ReadBy: by, Reason: fmt.Sprintf("the stored data is in a later form than nestbox %s reads (%s), and %s; %s",
		in.To.Version, strings.Join(forms, "; "), copies, who)}
}

// readBy are the releases from the version in place down to the first that does
// not read the data as it is, the lowest first.
func (in In) readBy() []string {
	below := slices.DeleteFunc(slices.Clone(in.Releases), func(i releases.Info) bool { return releases.Compare(i.Version, in.From) >= 0 })
	slices.SortFunc(below, func(a, b releases.Info) int { return releases.Compare(b.Version, a.Version) })
	out := []string{in.From}
	for _, i := range below {
		if slices.ContainsFunc(in.Forms, func(f Form) bool { return tooNew(i, f.Name, f.Have) }) {
			break
		}
		out = append(out, i.Version)
	}
	slices.Reverse(out)
	return slices.Compact(out)
}

// Question is what the user is asked before a way back is gone.
type Question struct {
	// Says is the statement, which a run without a terminal prints too; it ends with a
	// line's end.
	Says string
	// Asks is the question itself; only yes goes back.
	Asks string
	// HandsOff: the yes also turns plugin.by_hand off, before the program changes.
	HandsOff bool
}

// Asked is what Find does not know.
type Asked struct {
	// Resting are the extensions that the earlier version cannot run, of the versions in
	// Way.Check.
	Resting []switchlog.Extension
	// ByHand: this nestbox's tools are in the sessions opened by hand.
	ByHand bool
	Now    time.Time
}

// Question gives the question; ok is false where nothing is lost and nothing
// rests, and the host goes back without one.
func (w *Way) Question(a Asked) (q Question, ok bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "nestbox %s → %s\n", w.From, w.To)
	if w.Copy != nil {
		at := w.Copy.List.At.Time
		fmt.Fprintf(&b, "\nThe data goes back to the copy of %s. Written since then and lost:\n  settings, messages, events and usage records%s.\n",
			textfmt.Time(at, w.zone), span(a.Now.Sub(at)))
		b.WriteString(w.versions())
	}
	noTools := a.ByHand && w.leavesByHand()
	if w.Copy == nil && (len(a.Resting) > 0 || noTools) {
		b.WriteString("\n")
	}
	if len(a.Resting) > 0 {
		fmt.Fprintf(&b, "Extensions that do not run on %s (kept, with their settings and data):\n", w.To)
		for _, x := range a.Resting {
			fmt.Fprintf(&b, "  %s: %s\n", strings.TrimSpace(x.Name+" "+x.Version), strings.Join(strings.Fields(strings.Join(x.Problems, "; ")), " "))
		}
	}
	if len(w.Added) > 0 {
		fmt.Fprintf(&b, "Installed since then and no longer there: %s.\n", named(w.Added, func(m Moved) string { return m.From }))
	}
	if len(w.Removed) > 0 {
		whose := "its"
		if len(w.Removed) > 1 {
			whose = "their"
		}
		fmt.Fprintf(&b, "Removed since then and listed again, without %s files: %s.\n", whose, named(w.Removed, func(m Moved) string { return m.To }))
	}
	if noTools {
		b.WriteString("Nestbox's tools go from sessions opened by hand; turn them on again after the next update.\n")
	}
	return Question{Says: b.String(), Asks: fmt.Sprintf("Go back to %s? [y/N] ", w.To), HandsOff: noTools}, w.Copy != nil || len(a.Resting) > 0 || noTools
}

// named lists extensions with a version of each.
func named(those []Moved, version func(Moved) string) string {
	out := make([]string, len(those))
	for i, m := range those {
		out[i] = m.Name + " " + version(m)
	}
	return strings.Join(out, ", ")
}

// leavesByHand says whether the earlier version has no setting for the tools in
// sessions opened by hand, and so could neither load them nor take them out.
func (w *Way) leavesByHand() bool {
	return releases.ValidVersion(w.To) && releases.Compare(w.To, byHandSince) < 0
}

// versions is what is said of Claude Code and the extensions, "" where all stay.
func (w *Way) versions() string {
	var parts []string
	for _, m := range append([]Moved{w.Claude}, w.Extensions...) {
		switch {
		case m == Moved{}:
		case len(parts) == 0:
			parts = append(parts, m.Name+" goes back to "+m.To)
		default:
			parts = append(parts, m.Name+" to "+m.To)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	line := strings.Join(parts, ", ")
	if len(w.Extensions) > 0 {
		line += "; the extensions' own data stays as it is"
	}
	line += ".\n"
	if w.Claude != (Moved{}) { // nothing holds the one that is left
		line += "After that Claude Code may be updated again by itself, as update.claude says.\n"
	}
	return line
}

// span writes the time since the copy, " of 3 days", in whole units, rounded up, so
// that it never says less than is lost; "" where the clock was set back since.
func span(d time.Duration) string {
	unit, name := time.Minute, "minutes"
	switch {
	case d < 0:
		return ""
	case d <= time.Minute:
		return " of 1 minute"
	case d > 24*time.Hour:
		unit, name = 24*time.Hour, "days"
	case d > time.Hour:
		unit, name = time.Hour, "hours"
	}
	return fmt.Sprintf(" of %d %s", (d+unit-1)/unit, name)
}
