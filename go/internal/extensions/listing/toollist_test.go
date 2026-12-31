package listing

import (
	"strings"
	"testing"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

func TestTheSendToolNamesTheExtensionsThatTakeMessages(t *testing.T) {
	x := func(name string, from extform.Allowed, kinds ...string) *extform.Installed {
		s := &extform.Sending{From: from}
		for _, k := range kinds {
			s.Subscribe = append(s.Subscribe, manifest.Take{Kind: k})
		}
		return &extform.Installed{Name: name, Manifest: &manifest.Manifest{Brief: "does " + name}, Record: extform.Record{Messages: s}}
	}
	all := extform.Allowed{All: true}
	list := []*extform.Installed{x("ci", all, manifest.TakesMessage), x("asks", all, manifest.TakesReply),
		x("closed", extform.Allowed{}, manifest.TakesMessage), x("chat", extform.Allowed{Folders: []string{"web"}}, manifest.TakesMessage),
		{Name: "broken"}}
	if got := receivers(list, "web"); got != " Extensions that take messages, as to: extension:ci (does ci); extension:chat (does chat)." {
		t.Errorf("receivers: %q", got)
	}
	if got := receivers(list, "docs"); got != " Extensions that take messages, as to: extension:ci (does ci)." {
		t.Errorf("receivers from another folder: %q", got)
	}
	if got := receivers(list[1:3], "web"); got != "" || strings.Contains(receivers(list, "web"), "person:") {
		t.Errorf("none: %q", got)
	}
	// An inbox extension adds people, and names itself.
	relay := x("relay", all, manifest.TakesMessage, manifest.TakesReply)
	relay.Manifest.Inbox = &manifest.Inbox{Schemes: []manifest.Scheme{{Scheme: manifest.SchemePerson, Names: []string{"person", "people"}}}}
	relay.Record.Messages.Inbox = relay.Manifest.Inbox
	if got := receivers([]*extform.Installed{relay}, "web"); !strings.Contains(got, "through the inbox extension relay, as to: person:<name>") ||
		!strings.Contains(got, "inbox_targets") || strings.Contains(got, "/<folder>") || strings.Contains(got, "extension:relay") {
		t.Errorf("people: %q", got)
	}
	link := x("link", all, manifest.TakesMessage)
	link.Manifest.Inbox = &manifest.Inbox{Schemes: []manifest.Scheme{{Scheme: "ticket", Names: []string{"ticket", "tickets"}}, {Scheme: "host", Names: []string{"host", "hosts"}, Folders: true}}}
	link.Record.Messages.Inbox = link.Manifest.Inbox
	if got := receivers([]*extform.Installed{link}, "web"); got != " Through the inbox extension link, as to: host:<name> or host:<name>/<folder>; inbox_targets lists them."+
		" Through the inbox extension link, as to: ticket:<name>; inbox_targets lists them." {
		t.Errorf("other schemes: %q", got)
	}
}
