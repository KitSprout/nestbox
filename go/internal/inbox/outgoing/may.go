package outgoing

import (
	"fmt"

	"nestbox/internal/extform"
	"nestbox/internal/inbox/extapi"
	"nestbox/internal/manifest"
)

// Asked is a message that somebody has an extension given, for itself or for a target.
type Asked struct {
	manifest.Thing
	// Own says that it answers a message that the extension sent or brought in.
	Own bool
	// Session says that a session of Folder has it given, and User that a person at a
	// terminal does, whom no row of an extension's binds.
	Session, User bool
	Folder        string
}

// Taken says whether the extension takes the message, and why it is refused, "" where it
// is not: an answer to a message of its own never is, whatever its row says, and is kept
// in the inbox where the extension takes none. to is the target's address, "" for the
// extension itself.
func (a Asked) Taken(name string, s extform.Sending, to string) (taken bool, why string) {
	_, taken = manifest.TakeFor(s.Subscribe, a.Thing)
	may := a.User || a.Session && s.From.In(a.Folder)
	switch folder := orNone(a.Folder); {
	case a.Own:
		return taken, ""
	case a.Kind != manifest.TakesMessage || !manifest.Takes(s.Subscribe, manifest.TakesMessage):
		return false, fmt.Sprintf("Extension %s takes no messages; a session can only reply to a message the extension sent.", name)
	case !may && to != "":
		return false, fmt.Sprintf("Sessions of %s may not write to %s through extension %s; run 'nestbox extensions set %s' "+
			"in a terminal to allow it.", folder, extapi.TargetsOf(s.Inbox, to), name, name)
	case !may:
		return false, fmt.Sprintf("Sessions of %s may not send to extension %s; run 'nestbox extensions set %s' in a terminal to allow it.",
			folder, name, name)
	case !taken:
		return false, fmt.Sprintf("Extension %s takes only %s; nothing was sent.", name, manifest.What(s.Subscribe))
	}
	return true, ""
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// TooLarge says why a text of size bytes is refused, "" where it is not: maxKB is the
// host's limit, 0 for none, and in what an inbox extension that is to carry it declares, nil
// for any other. to is the target that it is for.
func TooLarge(size, maxKB int, name string, in *manifest.Inbox, to string) string {
	limit, what := maxKB, "messaging.max_body_kb"
	if in != nil && in.MaxTextKB > 0 && (limit == 0 || in.MaxTextKB < limit) {
		limit, what = in.MaxTextKB, "extension "+name
	}
	if limit == 0 || size <= limit*1024 {
		return ""
	}
	advice := "write the content to a file and send its path instead"
	if to != "" {
		advice = "a " + extapi.TargetOf(in, to) + " elsewhere cannot read a file of this host, so shorten the message or split it"
	}
	return fmt.Sprintf("The message is %d KB, over the %d KB %s allows; %s.", (size+1023)/1024, limit, what, advice)
}
