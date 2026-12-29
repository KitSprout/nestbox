package extapi

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/core/installed"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
	"nestbox/internal/store"
)

// stand is the installed extensions as the inbox asks for them.
type stand struct {
	installed.Extensions
	list    []extension.InboxExtension
	targets map[string][]extension.Target
}

func (s stand) Inboxes() []extension.InboxExtension { return slices.Clone(s.list) }

func (s stand) Targets(*store.Tx) (map[string][]extension.Target, error) { return s.targets, nil }

func inboxOf(name string, schemes ...manifest.Scheme) extension.InboxExtension {
	return extension.InboxExtension{Name: name, Inbox: manifest.Inbox{Schemes: schemes},
		Sending: extension.Sending{From: extension.Allowed{Folders: []string{"docs"}}, Subscribe: []manifest.Take{{Kind: manifest.TakesMessage}}}}
}

var known = stand{list: []extension.InboxExtension{
	inboxOf("desk", manifest.Scheme{Scheme: "ticket", Names: []string{"ticket", "tickets"}}),
	inboxOf("link", manifest.Scheme{Scheme: "host", Names: []string{"computer", "computers"}, Folders: true}, manifest.Scheme{Scheme: "ticket", Names: []string{"ticket", "tickets"}}),
	{Name: "relay", Inbox: manifest.Inbox{Kinds: []string{manifest.KindPerson}}},
}, targets: map[string][]extension.Target{
	"desk":  {{Scheme: "ticket", Name: "42", Title: "The lift", Folders: []string{"of a manifest before"}}, {Scheme: "ticket", Name: "7"}, {Scheme: "gone", Name: "x"}},
	"link":  {{Scheme: "host", Name: "studio-2", Folders: []string{"docs"}}, {Scheme: "ticket", Name: "7"}},
	"relay": {{Scheme: "person", Name: "amy", Folders: []string{"notes"}}, {Scheme: "person", Name: "ζωή"}},
}}

func TestATargetOfAnySchemeIsFoundByItsAddress(t *testing.T) {
	for to, want := range map[string]string{
		"ticket:42": "desk ticket:42", "ticket:7@link": "link ticket:7", " host:studio-2/web/3 ": "link host:studio-2/web/3",
		"person:amy": "relay person:amy", "person:amy/notes": "relay person:amy/notes", "person:amy@relay/notes": "relay person:amy/notes", "person:ζωη\u0301": "relay person:ζωή",
	} {
		at, _ := manifest.TargetOf(to)
		x, address, _, why := Find(nil, known, at, to)
		if got := x.Name + " " + address; got != want {
			t.Errorf("%s: %q, %s", to, got, why)
		}
	}
	for to, want := range map[string][2]string{
		"ticket:7":         {"target_ambiguous", "Ticket 7 is registered by desk and link; nothing was sent. Write ticket:7@desk"},
		"ticket:8":         {"target_unknown", "No ticket ticket:8 is registered; call inbox_targets"},
		"ticket:42@link":   {"target_unknown", "No ticket"},
		"person:amy@":      {"target_unknown", "No person"},
		"ticket:42/docs":   {"target_unknown", "A ticket has no folders: write ticket:42."},
		"person:amy smith": {"target_unknown", "No person person:amy smith is registered"},
		"note:ideas":       {"target_unknown", "This host has no folder or session note:ideas; nothing was sent."},
	} {
		at, _ := manifest.TargetOf(to)
		if _, _, reason, why := Find(nil, known, at, to); reason != want[0] || !strings.HasPrefix(why, want[1]) {
			t.Errorf("%s: %s, %s", to, reason, why)
		}
	}
}

func TestTheListHasARowForEachTargetAndFolderOfASchemeStillDeclared(t *testing.T) {
	var got []string
	for _, x := range known.list {
		for _, r := range rowsOf(x, known.targets[x.Name]) {
			title := "-"
			if r.Title != nil {
				title = *r.Title
			}
			got = append(got, r.Target+" "+*r.Via+" "+title)
		}
	}
	want := []string{"ticket:42 desk The lift", "ticket:7 desk -", "host:studio-2 link -", "host:studio-2/docs link -", "ticket:7 link -", "person:amy relay -", "person:amy/notes relay -", "person:ζωή relay -"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestAnotherHostIsHintedAtOnlyWhereATargetHasFolders(t *testing.T) {
	if got := Elsewhere(known.list, "studio-2/web"); got != "This host knows no host studio-2; to write to a computer through an inbox extension, write host:studio-2/web. Nothing was sent." {
		t.Error(got)
	}
	if got := Elsewhere(known.list[2:], "laptop/notes"); !strings.HasSuffix(got, "to write to a person through an inbox extension, write person:laptop/notes. Nothing was sent.") {
		t.Error(got)
	}
	for _, c := range []struct {
		list []extension.InboxExtension
		to   string
	}{{known.list[:1], "studio-2/web"}, {nil, "studio-2/web"}, {known.list, "studio-2/web/1"}, {known.list, "web"}} {
		if got := Elsewhere(c.list, c.to); got != "" {
			t.Errorf("%s: %s", c.to, got)
		}
	}
}

func TestWhoMayWriteIsSaidWithTheNameOfTheScheme(t *testing.T) {
	desk := known.list[0]
	if why := MayWrite(desk, "ticket:42", true, "docs", nil, nil); why != "" {
		t.Error(why)
	}
	if why := MayWrite(desk, "ticket:42", true, "web", nil, nil); !strings.HasPrefix(why, "Sessions of web may not write to tickets through extension desk;") {
		t.Error(why)
	}
	if why := MayWrite(known.list[2], "person:amy", true, "web", nil, nil); !strings.HasPrefix(why, "Sessions of web may not write to people through extension relay;") {
		t.Error(why)
	}
}
