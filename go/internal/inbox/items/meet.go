package items

import (
	"encoding/json"
	"maps"
	"slices"
)

// Meet says that a message can be for both items of the list, so that their order decides.
// carriers is as for Idle; where it is not known who brings in the messages of a target,
// an item for an extension counts as one that takes them.
func (l List) Meet(a, b Item, carriers func(target string) []string) bool {
	if carriers == nil {
		carriers = func(string) []string { return nil }
	}
	if l.nothing(a) || l.nothing(b) {
		return false
	}
	from := func(x, y Sender) bool {
		brings := func(ext, target Sender) bool {
			if ext.Extension == "" || target.Target == "" {
				return false
			}
			by := carriers(target.Target)
			return len(by) == 0 || slices.Contains(by, ext.Extension)
		}
		return x == y || x.Folder != "" && x.Folder == folderOf(y.Session) || y.Folder != "" && y.Folder == folderOf(x.Session) ||
			brings(x, y) || brings(y, x)
	}
	return meet(a.From, b.From, from) && meet(a.to(), b.to(), func(x, y Receiver) bool { return x == y }) && meet(a.Kinds, b.Kinds, same) &&
		l.sessionsMeet(a, b)
}

func meet[T comparable](f, g Field[T], both func(a, b T) bool) bool {
	return !f.Given || !g.Given || slices.ContainsFunc(f.Values, func(a T) bool {
		return slices.ContainsFunc(g.Values, func(b T) bool { return both(a, b) })
	})
}

// sessionsMeet: two items that name sessions of two folders are both for messages of no
// folder alone, which only an extension brings in.
func (l List) sessionsMeet(a, b Item) bool {
	x, y := a.Session, b.Session
	if !x.Named() || !y.Named() || x == y || x.Folder == "" || y.Folder == "" || x.Folder == y.Folder {
		return true
	}
	outside := func(f Field[Sender]) bool {
		return !f.Given || slices.ContainsFunc(f.Values, func(s Sender) bool { return s.Extension != "" || s.Target != "" })
	}
	return outside(a.From) && outside(b.From)
}

// WithinMatch says that every message that b matches is one that a matches, as far as
// their senders, receivers, kinds and labels say.
func WithinMatch(a, b Item, carriers func(target string) []string) bool {
	a.Session, b.Session = Session{}, Session{}
	return slices.Contains((List{Items: []Item{a, b}}).Idle(carriers), Idle{Item: 1, By: 0})
}

// Match is what an item written in a list matches, without its session, in one form: two
// items that differ only in their way, content, timing and session have the same.
func Match(written any) string {
	t, ok := written.(map[string]any)
	if !ok {
		return ""
	}
	t = maps.Clone(t)
	for _, f := range []string{fieldWay, fieldContent, fieldTiming, fieldSession} {
		delete(t, f)
	}
	for _, f := range []string{fieldFrom, fieldTo, fieldKind, fieldLabel} {
		if v, given := t[f]; given {
			list, is := v.([]any)
			if !is {
				list = []any{v}
			}
			var texts []string
			for _, x := range list {
				b, _ := json.Marshal(x)
				texts = append(texts, string(b))
			}
			slices.Sort(texts)
			t[f] = slices.Compact(texts)
		}
	}
	b, _ := json.Marshal(t)
	return string(b)
}

// Senders tells what the item is for apart: whether messages of this host's sessions are
// among it, and of whom else (an extension's, a target's); anyone where no sender is given.
func (it Item) Senders() (sessions, outside, anyone bool) {
	if !it.From.Given {
		return true, true, true
	}
	for _, s := range it.From.Values {
		if s.Extension != "" || s.Target != "" {
			outside = true
		} else {
			sessions = true
		}
	}
	return sessions, outside, false
}

// Replies says that the item is for replies alone.
func (it Item) Replies() bool {
	return it.Kinds.Given && !slices.Contains(it.Kinds.Values, KindMessage)
}
