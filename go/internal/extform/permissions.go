package extform

import (
	"slices"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/manifest"
)

// takesText says what an extension gets from the inbox.
func takesText(takes []manifest.Take) string {
	var parts []string
	for _, k := range [][2]string{{manifest.TakesMessage, "the messages sessions send to it"},
		{manifest.TakesReply, "the replies to its own messages"}, {manifest.TakesState, "how its own messages stand"},
		{manifest.TakesEvent, "events of nestbox"}} {
		if manifest.Takes(takes, k[0]) {
			parts = append(parts, k[1])
		}
	}
	return manifest.AndList(parts)
}

// Permissions are the lines the user agrees to by adding an extension, those of
// each capability that its manifest has.
func Permissions(m *manifest.Manifest) []string {
	var out []string
	// say adds a line of a capability, word filled in; none without a word.
	say := func(c decl.ExtensionCapability, i int, of, word string) {
		if word != "" {
			out = append(out, strings.ReplaceAll(c.Permission[i], "{"+of+"}", word))
		}
	}
	if m.Messages != nil {
		say(manifest.MessagesCapability, 0, "send", m.Messages.Send)
		line := 1
		if !slices.ContainsFunc(m.Messages.Subscribe, func(t manifest.Take) bool { return len(t.Run) > 0 }) {
			line = 2 // its background service takes them, or its own program asks
		}
		say(manifest.MessagesCapability, line, "takes", takesText(m.Messages.Subscribe))
	}
	if m.Inbox != nil {
		say(manifest.InboxCapability, 0, "names", TargetsText(m.Inbox.Schemes))
		say(manifest.InboxCapability, 1, "sender", manifest.SenderText(m.Inbox.Sender))
	}
	if m.Fetch != nil {
		out = append(out, FetchText(m.Fetch.Timing.Every))
	}
	if m.Report != nil {
		out = append(out, ReportText(m.Report.Proposed()))
	}
	if m.Service != nil {
		out = append(out, manifest.ServiceCapability.Permission[0])
	}
	return out
}

// BeginsLabel and BeginsOff are the line after the permissions on a background service that
// does not run once the extension is added.
const (
	BeginsLabel = "Its background service"
	BeginsOff   = "off at first"
)

// TargetsText names what the targets of schemes are.
func TargetsText(schemes []manifest.Scheme) string {
	var out []string
	for _, s := range schemes {
		out = append(out, s.Names[1])
	}
	return manifest.AndList(out)
}
