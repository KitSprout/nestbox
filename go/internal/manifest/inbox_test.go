package manifest_test

import (
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/manifest"
)

func TestAnInboxExtensionDeclaresWhatItCarriesBesideItsMessagesAndNothingElseIsOne(t *testing.T) {
	var head = extdir.Head("relay", "1.0.0", "b")
	const both = `"messages": {"subscribe": [{"kind": "message", "run": ["./x.sh"]}, {"kind": "reply", "run": ["./x.sh"]}, {"kind": "state", "run": ["./x.sh"]}]}`
	m, err := manifest.Parse([]byte(head+`, `+both+`, "inbox": {"schemes": [{"scheme": "person", "names": ["person", "people"]}], "max_text_kb": 16, "sender": ["title", "device"]}}`), "0.5.0")
	if err != nil || m.Inbox == nil || len(m.Inbox.Schemes) != 1 || m.Inbox.MaxTextKB != 16 || len(m.Inbox.Sender) != 2 {
		t.Fatalf("inbox: %+v %v", m, err)
	}
	if s, ok := m.Inbox.Scheme(manifest.SchemePerson); !ok || s.Folders || s.Names[1] != "people" {
		t.Errorf("its scheme: %+v", s)
	}
	if p := m.InboxProblem(8); !strings.Contains(p, "above this host's messaging.max_body_kb of 8") || m.InboxProblem(64) != "" || m.InboxProblem(0) != "" {
		t.Fatalf("the host's limit: %q", p)
	}
	// Only messages: no inbox extension.
	m, err = manifest.Parse([]byte(head+`, "messages": {"subscribe": [{"kind": "message", "run": ["./x.sh"]}]}}`), "0.5.0")
	if err != nil || m.Inbox != nil {
		t.Fatalf("notes: %+v %v", m, err)
	}
	if _, ok := m.Inbox.Scheme(manifest.SchemePerson); ok {
		t.Error("one without inbox has a scheme")
	}
}
