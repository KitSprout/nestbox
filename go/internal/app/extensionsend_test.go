package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// A message goes in by a command and over the channel of the extension's service by the same
// way, so that one that was written by the one is known by the other; how the messages come in
// stands in the configuration, which the program is told of as the lists change, and in the list.
func TestACommandAndAChannelSendTheSameMessageOnceAndTheListsAreInTheConfiguration(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Folders: []string{"docs", "web"}, Before: func(lay layout.Layout) {
		dir := filepath.Join(lay.Home, "relay")
		folders := "schema = 2\n"
		for _, f := range []string{"docs", "web"} {
			at := filepath.Join(lay.Home, f)
			folders += fmt.Sprintf("[[folder]]\nshort = %q\npath = %q\n", f, at)
			if err := os.MkdirAll(at, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Dir(lay.FolderSettings()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lay.FolderSettings(), []byte(folders), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for name, text := range map[string]string{"run.sh": "sleep 1000\n", manifest.File: `{"interface": 2, "name": "relay", "version": "1.0.0", "brief": "b",
			"messages": {"send": "news"}, "service": {"run": ["sh", "./run.sh"], "channel": "stdio"}}`} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := coretest.SaveExtension(lay, "relay", extform.Record{ServiceAsked: true, Source: extform.Source{Kind: extform.FromFolder, Address: dir},
			Messages: &extform.Sending{Folders: []string{"docs", "web"}, Handling: extform.HandlingData}}); err != nil {
			t.Fatal(err)
		}
	}}, offlineModules()...)
	h.Settle()
	service, read := ipc.Extension("relay"), 0
	heard := func() (out []map[string]any) {
		t.Helper()
		all := h.Keeper.Sent(ipc.TypeChannelIn)
		for _, m := range all[read:] {
			var line map[string]any
			if err := json.Unmarshal([]byte(m.Line), &line); err != nil {
				t.Fatal(err)
			}
			out = append(out, line)
		}
		read = len(all)
		return out
	}
	deliver := func(config any) string {
		b, _ := json.Marshal(config.(map[string]any)["choices"].(map[string]any)["messages"].(map[string]any)["deliver"])
		return string(b)
	}
	hello := heard()
	if len(hello) != 1 || deliver(hello[0]["config"]) != `{"":{"way":"manual"},"docs":{"way":"manual"},"web":{"way":"manual"}}` {
		t.Fatalf("the hello: %v", hello)
	}
	write := func(line string) map[string]any {
		t.Helper()
		h.Keeper.Wrote(service, line)
		h.Settle()
		got := heard()
		if len(got) != 1 {
			t.Fatalf("answered with %v", got)
		}
		return got[0]
	}
	h.Keeper.Wrote(service, fmt.Sprintf(`{"protocol":2,"type":"hello","id":%q}`, hello[0]["id"]))
	h.Settle()

	const line = `{"protocol":2,"type":"send","id":%q,"text":"built","to":"docs","source_msg_id":"b-41"}`
	first := write(fmt.Sprintf(line, "r1"))
	command := func(id string) map[string]any {
		t.Helper()
		var reply extform.RequestReply
		h.Decode(h.Call(coretest.Other(), false, extform.OpRequest, extform.RequestArgs{Extension: "relay", Credential: extform.Credential(h.Layout, "relay"), Request: json.RawMessage(fmt.Sprintf(line, id))}), &reply)
		var a map[string]any
		if err := json.Unmarshal(reply.Answer, &a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	for what, a := range map[string]map[string]any{"by a command": command("cli-1"), "the channel's own again": write(fmt.Sprintf(line, "r1"))} {
		if a["error"] != nil || a["message_id"] != first["message_id"] || a["duplicate"] != (what == "by a command") {
			t.Errorf("%s: %v, the first %v", what, a, first)
		}
	}
	refused := h.Call(coretest.Other(), false, extform.OpRequest, extform.RequestArgs{Extension: "relay", Credential: "another", Request: json.RawMessage(fmt.Sprintf(line, "r9"))})
	var reply extform.RequestReply
	if h.Decode(refused, &reply); !strings.Contains(string(reply.Answer), `"code":"not_allowed"`) {
		t.Errorf("another's credential: %s", reply.Answer)
	}
	if l := h.EventsOf("message_rejected"); len(l) != 1 || l[0].Fields["reason"] != "source" || l[0].Fields["sender"] != "extension:relay" {
		t.Errorf("recorded: %+v", l)
	}

	// The user changes how messages come in on the folder's own page.
	var made struct {
		ID string `json:"id"`
	}
	h.Decode(h.Call(coretest.Terminal(), true, "settings", map[string]any{"changes": []extform.DeliveryEdit{{Key: "folder.deliver", Folder: "docs",
		Value: `[{from = "extension:relay", way = "automatic"}]`}}}), &made)
	h.Call(coretest.Terminal(), true, coredecl.OpConfirm, map[string]string{"id": made.ID})
	h.Settle()
	told := heard()
	if len(told) != 1 || told[0]["what"] != "config_changed" || deliver(told[0]["config"]) != `{"":{"way":"manual"},"docs":{"way":"automatic"},"web":{"way":"manual"}}` {
		t.Fatalf("told: %v", told)
	}
	rows := string(h.Public(extform.OpList, extform.ListArgs{}, false))
	if want := `"deliver":{"":{"way":"manual","timing":null,"session":null},"docs":{"way":"automatic","timing":null,"session":null},"web":{"way":"manual","timing":null,"session":null}}`; !strings.Contains(rows, want) {
		t.Errorf("the list has no\n%s\n%s", want, rows)
	}
}
