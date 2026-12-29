package backup

// What a restore says: the statement a yes is asked for, what is true after it, what
// stands when it did not go through, and the way back.

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/textfmt"
)

// namedMax is how many files a text of a restore names before it counts the rest.
const namedMax = 10

// askAgain is what to do about a restore that did not go through.
const askAgain = "Ask for the restore again; it then states what it replaces now."

func filesText(n int) string { return fmt.Sprintf("%d %s", n, plural(n, "file", "files")) }

func (m *Module) home(p string) string { return textfmt.HomePath(p, m.c.Layout().Home) }

// named lists paths in a sentence, the first ones by their names and how many more
// there are.
func (m *Module) named(paths []string, most int) string {
	var out []string
	for i, p := range paths {
		if i == most {
			out = append(out, fmt.Sprintf("%d more", len(paths)-most))
			break
		}
		out = append(out, m.home(p))
	}
	if n := len(out); n > 1 {
		return strings.Join(out[:n-1], ", ") + " and " + out[n-1]
	}
	return strings.Join(out, "")
}

// labelled are lines of one label for each of the texts, the first ones, and one that
// says how many more there are.
func labelled(label string, texts []string) (out []string) {
	for i, t := range texts {
		if i == namedMax {
			return append(out, fmt.Sprintf("%s: %d more", label, len(texts)-namedMax))
		}
		out = append(out, label+": "+t)
	}
	return out
}

// restoreText is the statement of a restore, by its parts: the one line of a list,
// the summary, and the rows, which name every file that is replaced.
func (m *Module) restoreText(a RestoreContent, d restoreDetails) (what, sentence string, lines []string) {
	var replaced []string
	same := 0
	for _, it := range d.Items {
		switch {
		case it.replaces():
			replaced = append(replaced, m.home(it.Target)+kindText(it.There))
		case it.Same:
			same++
		}
	}
	what = fmt.Sprintf("restore %s (%s) to %s", m.subjectText(d.What), filesText(len(d.Items)), m.placeText(a.To))
	sentence = confirm.Capital(what)
	if n := len(replaced); n > 0 {
		sentence += " and replace " + filesText(n) + " there"
	}
	lines = []string{"From: " + m.home(d.Destination)}
	if len(d.Items) == 1 {
		lines = append(lines, "File: "+m.targetText(d.Items[0]))
	} else {
		named := labelled("File replaced", replaced)
		if len(replaced) > namedMax {
			named[namedMax] += "; 'nestbox changes show " + change.ThisChange + "' lists them all"
		}
		lines = append(lines, named...)
	}
	if len(replaced) > 0 {
		lines = append(lines, "Replaced: each file there is kept, with "+preRestore+"<time> added to its name")
	}
	if same > 0 {
		lines = append(lines, "Left as it is, the same as the backup: "+filesText(same))
	}
	lines = append(lines, labelled("Left out, in progress", d.Skipped)...)
	lines = append(lines, labelled("Not considered, its manifest cannot be read", prefixed("run ", d.Unreadable))...)
	homes := func(paths []string) (out []string) {
		for _, p := range paths {
			out = append(out, m.home(p))
		}
		return out
	}
	lines = append(lines, labelled("Not restored, a newer backup has a file or a folder in its place", homes(d.Clash))...)
	return what, sentence + ".", append(lines, labelled("Not restored, no intact copy in the backups", homes(d.Missing))...)
}

func prefixed(prefix string, texts []string) []string {
	out := make([]string, len(texts))
	for i, t := range texts {
		out[i] = prefix + t
	}
	return out
}

// kindText says of what is replaced that it is no file.
func kindText(t *there) string {
	if t == nil || t.Kind == thereFile {
		return ""
	}
	return " (" + map[string]string{thereFolder: "a folder", thereLink: "a link", thereOther: "no regular file"}[t.Kind] + ")"
}

// placeText is where a restore writes.
func (m *Module) placeText(to string) string {
	if to == "" {
		return "its original place"
	}
	return m.home(to)
}

// targetText is the file that a restore of one file writes, and what is there now:
// none, or one that it replaces.
func (m *Module) targetText(it item) string {
	switch {
	case !it.Exists:
		return m.home(it.Target) + " (no file there now)"
	case kindText(it.There) != "":
		return m.home(it.Target) + strings.Replace(kindText(it.There), ")", " is there now)", 1)
	}
	return m.home(it.Target) + " (one is there now)"
}

// nameOf is what a restore was asked for as a result line names it.
func nameOf(a RestoreContent, d restoreDetails) string {
	if d.What == entryName {
		return confirm.Capital(entryName)
	}
	if a.Session != "" {
		return a.Session
	}
	return a.Folder
}

func readRestore(r confirm.Record) (a RestoreContent, d restoreDetails, ok bool) {
	ok = json.Unmarshal([]byte(r.Content), &a) == nil && json.Unmarshal([]byte(r.Details), &d) == nil && len(d.Items) > 0
	return a, d, ok
}

// restoreReplaces are the files that a restore was stated to replace. One that a
// version before planned has them among its items alone.
func restoreReplaces(r confirm.Record) []string {
	_, d, _ := readRestore(r)
	if d.Replaces != nil {
		return d.Replaces
	}
	var out []string
	for _, it := range d.Items {
		if it.replaces() {
			out = append(out, it.Target)
		}
	}
	return out
}

// restoredOutcome is the result line of a confirmed restore: what it restored and
// where, what it kept, and what it left out that was to be restored.
func (m *Module) restoredOutcome(r confirm.Record) string {
	a, d, ok := readRestore(r)
	if !ok {
		return ""
	}
	text := nameOf(a, d) + " is restored to " + m.placeText(a.To) + "."
	if len(d.Kept) > 0 {
		text += " " + m.keptText(d)
	}
	if left := append(slices.Clone(d.Skipped), d.Left...); len(left) > 0 {
		text += " Left out, since in progress: " + m.named(left, namedMax) + "."
	}
	if n := len(d.Missing) + len(d.Clash); n > 0 {
		text += " Not restored: " + m.named(append(slices.Clone(d.Missing), d.Clash...), namedMax) + "."
	}
	return text
}

// restoreWaiting says of a restore under way what it writes.
func (m *Module) restoreWaiting(r confirm.Record) string {
	_, d, ok := readRestore(r)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%s of %s %s being restored; 'nestbox changes show %s' tells how it ended.", filesText(len(d.Items)), m.subjectText(d.What),
		plural(len(d.Items), "is", "are"), r.ID)
}

// keptText says where the files are that a restore replaced.
func (m *Module) keptText(d restoreDetails) string {
	if len(d.Kept) == 1 {
		return "The file it replaced is kept as " + m.home(d.Kept[0]) + "."
	}
	return fmt.Sprintf("The %s it replaced are kept beside the restored ones, with %s added to their names.", filesText(len(d.Kept)), d.Stamp)
}

// steps is what a restore did that ended before its end.
func (d restoreDetails) steps() string {
	text := filesText(len(d.Written)) + " restored"
	if len(d.Kept) > 0 {
		text += ", what they replaced is kept with " + d.Stamp + " added to its name"
	}
	return text
}

// restoreInstead is how the state of before a restore is had again, which no revert
// gives back.
func (m *Module) restoreInstead(r confirm.Record) string {
	_, d, ok := readRestore(r)
	switch {
	case !ok || r.State != confirm.Applied || d.Stamp == "": // before it is applied, or by a version that did not tell
		return ""
	case len(d.Kept)+len(d.Written) == 0:
		return ""
	case len(d.Kept) == 0:
		return "It replaced no file; to be without what it wrote, delete " + m.named(d.Written, namedMax) + "."
	}
	text := m.keptText(d)
	if len(d.Kept) == 1 {
		text += " To have it back, rename it to its name without " + d.Stamp + "."
	} else {
		text += " They are " + m.named(d.Kept, namedMax) + ". To have one back, rename it to its name without " + d.Stamp + "."
	}
	var added []string
	for _, t := range d.Written {
		if !slices.ContainsFunc(d.Kept, func(k string) bool { return strings.HasPrefix(k, t+d.Stamp) }) {
			added = append(added, t)
		}
	}
	if len(added) > 0 {
		text += " Where no file was it wrote " + m.named(added, namedMax) + "; to be without them, delete them."
	}
	return text
}

// errorText is an error of a restore as a person reads it.
func (m *Module) errorText(err error) string {
	var changed *changedError
	var unwritten *unwritableError
	switch {
	case errors.As(err, &changed):
		n := len(changed.targets)
		return m.named(changed.targets, namedMax) + plural(n, " is", " are") + " not as " + plural(n, "it was", "they were") + " when this restore was stated"
	case errors.As(err, &unwritten):
		return m.home(unwritten.target) + " cannot be written (" + unwritten.err.Error() + ")"
	}
	return err.Error()
}

// whatToDo is the next step after a restore that changed nothing.
func whatToDo(err error) string {
	var changed *changedError
	var bad *mismatchError
	switch {
	case errors.As(err, &changed), errors.Is(err, errCutOff):
		return askAgain
	case errors.As(err, &bad), errors.Is(err, errNotPlanned):
		return "Ask for the restore again; where that fails too the copy is damaged and cannot be restored, but the other sessions of a folder can, one by one."
	}
	return "Put that right, then ask for the restore again."
}

// failedText says why a restore did not go through, what stands, and what to do.
func (m *Module) failedText(d restoreDetails, same []string, err error) string {
	why := m.errorText(err)
	if len(d.Written) == 0 {
		return why + "; nothing was changed. " + whatToDo(err)
	}
	in := map[string]bool{}
	for _, t := range append(slices.Clone(d.Written), same...) {
		in[t] = true
	}
	var rest []string
	for _, it := range d.Items {
		if !in[it.Target] {
			rest = append(rest, it.Target)
		}
	}
	text := fmt.Sprintf("%s; %d of %s are in place", why, len(d.Items)-len(rest), filesText(len(d.Items)))
	if len(d.Kept) > 0 {
		text += ", what they replaced is kept with " + d.Stamp + " added to its name"
	}
	return text + ". Not restored: " + m.named(rest, namedMax) + ". Ask for the restore again for the rest."
}
