package extension

import (
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/manifest"
	"nestbox/internal/textfmt"
)

// takesText says what an extension gets from the inbox.
func takesText(takes []manifest.Take) string {
	var parts []string
	for _, k := range [][2]string{{manifest.TakesMessage, "the messages sessions send to it"},
		{manifest.TakesReply, "the replies to its own messages"}, {manifest.TakesStatus, "how its own messages ended"},
		{manifest.TakesState, "the state changes of the messages it brought in"}, {manifest.TakesEvent, "events of nestbox"}} {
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
		say(manifest.MessagesCapability, 1, "takes", takesText(m.Messages.Subscribe))
	}
	if m.Inbox != nil {
		if len(m.Inbox.Schemes) == 0 {
			out = append(out, manifest.InboxText)
		} else {
			say(manifest.InboxCapability, 0, "names", targetsText(m.Inbox.Schemes))
		}
		say(manifest.InboxCapability, 1, "sender", strings.Join(m.Inbox.Sender, ", "))
	}
	if m.Fetch != nil {
		say(manifest.FetchCapability, 0, "every", textfmt.Span(m.Fetch.Timing.Every))
	}
	if m.Report != nil {
		out = append(out, ReportText(m.Report.Proposed()))
	}
	if m.Service != nil {
		out = append(out, manifest.ServiceCapability.Permission[0])
	}
	return out
}

// targetsText names what the targets of schemes are.
func targetsText(schemes []manifest.Scheme) string {
	var out []string
	for _, s := range schemes {
		out = append(out, s.Names[1])
	}
	return manifest.AndList(out)
}
