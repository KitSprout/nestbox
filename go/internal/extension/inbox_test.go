package extension

import (
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/manifest"
)

func TestAnInboxExtensionDeclaresWhatItCarriesBesideItsMessagesAndNothingElseIsOne(t *testing.T) {
	var head = extdir.Head("relay", "1.0.0", "b")
	const both = `"messages": {"subscribe": [{"kind": "message", "run": ["./x.sh"]}, {"kind": "reply", "run": ["./x.sh"]}, {"kind": "state", "run": ["./x.sh"]}]}`
	m, err := manifest.Parse([]byte(head+`, `+both+`, "inbox": {"kinds": ["person"], "max_text_kb": 16, "sender": ["title", "device"]}}`), "0.5.0")
	if err != nil || !m.Inbox.Carries(manifest.KindPerson) || m.Inbox.MaxTextKB != 16 || len(m.Inbox.Sender) != 2 {
		t.Fatalf("inbox: %+v %v", m, err)
	}
	if p := m.InboxProblem(8); !strings.Contains(p, "above this host's messaging.max_body_kb of 8") || m.InboxProblem(64) != "" || m.InboxProblem(0) != "" {
		t.Fatalf("the host's limit: %q", p)
	}
	for name, c := range map[string][2]string{
		"no reply entry": {`, "messages": {"subscribe": [{"kind": "message", "run": ["./x.sh"]}]}, "inbox": {"kinds": "person"}}`, "entries of the kinds message and reply"},
		"no messages":    {`, "commands": [{"name": "x", "kind": "query", "brief": "b", "run": ["./x.sh"]}], "inbox": {"kinds": "person"}}`, "entries of the kinds message and reply"},
		"another kind":   {`, ` + both + `, "inbox": {"kinds": ["host"]}}`, `the kind "host" is not known`},
		"no kinds":       {`, ` + both + `, "inbox": {}}`, "inbox.kinds is missing"},
		"a bad limit":    {`, ` + both + `, "inbox": {"kinds": "person", "max_text_kb": 0}}`, "at least 1"},
		"a bad field":    {`, ` + both + `, "inbox": {"kinds": "person", "sender": ["phone"]}}`, `the field "phone" is not known`},
		"the name":       {`, ` + both + `, "inbox": {"kinds": "person", "sender": ["name"]}}`, `inbox.sender: name is always given and is not listed; the fields that may be are account_id, title`},
		"state alone":    {`, "messages": {"subscribe": [{"kind": "state", "run": ["./x.sh"]}]}}`, "only an inbox extension takes"},
	} {
		if _, err := manifest.Parse([]byte(head+c[0]), "0.5.0"); err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Only messages: no inbox extension.
	if m, err := manifest.Parse([]byte(head+`, "messages": {"subscribe": [{"kind": "message", "run": ["./x.sh"]}]}}`), "0.5.0"); err != nil || m.Inbox != nil {
		t.Fatalf("notes: %+v %v", m, err)
	}
}

func TestAPersonIsWrittenAsPersonAndANameOfLettersDigitsAndAFewMarks(t *testing.T) {
	for _, ok := range []string{"amy", "A.b_c-9", strings.Repeat("x", 64)} {
		if manifest.CheckPersonName(ok) != nil {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "a b", "a/b", "amy@relay", strings.Repeat("x", 65)} {
		if manifest.CheckPersonName(bad) == nil {
			t.Errorf("%q taken", bad)
		}
	}
	if n, f, ok := manifest.PersonOf("person:amy/notes"); !ok || n != "amy" || f != "notes" || manifest.PersonAddress(n, f) != "person:amy/notes" {
		t.Fatalf("%q %q %v", n, f, ok)
	}
	if _, _, ok := manifest.PersonOf("notes"); ok {
		t.Fatal("a folder read as a person")
	}
}
