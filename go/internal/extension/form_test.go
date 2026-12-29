package extension

import (
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/manifest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestCarryDropsWhatTheOtherVersionHasNot(t *testing.T) {
	m, err := manifest.Parse([]byte(extdir.Head("cc", "2.0.0", "b")+`,
		"settings": [{"key": "kept", "ask": "k"}],
		"commands": [{"name": "act", "kind": "action", "brief": "b", "run": ["sh"]},
			{"name": "now-query", "kind": "query", "brief": "b", "run": ["sh"]}]}`), "0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	rec := Carry(Record{Settings: map[string]string{"kept": "1", "gone": "2"},
		Allowed: map[string]Allowed{"act": {All: true}, "now-query": {All: true}, "gone": {All: true}}}, m)
	if len(rec.Settings) != 1 || rec.Settings["kept"] != "1" || len(rec.Allowed) != 1 || !rec.Allowed["act"].All {
		t.Errorf("carried: %+v", rec)
	}
}

func TestAnAddressIsShownWithoutWhatItSignsInWith(t *testing.T) {
	for address, want := range map[string]string{
		"https://tok@example.com/you/nestbox-x":        "https://example.com/you/nestbox-x",
		"https://you:pw@example.com/you/nestbox-x.git": "https://example.com/you/nestbox-x.git",
		"https://example.com/you/nestbox-x":            "https://example.com/you/nestbox-x",
		"git@example.com:you/nestbox-x.git":            "git@example.com:you/nestbox-x.git",
		"ssh://git@example.com/you/nestbox-x":          "ssh://git@example.com/you/nestbox-x",
		"https://to%zz@example.com/you/nestbox-x":      "https://example.com/you/nestbox-x",
		"https://example.com/x?private_token=hush":     "https://example.com/x",
		"https://you:p?w@example.com/x#hush":           "https://example.com/x",
		"ftp://you:pw@example.com/x":                   "ftp://example.com/x",
		"HTTPS://you:pw@example.com/x":                 "https://example.com/x",
		"ssh://git:pw@example.com/x":                   "ssh://git@example.com/x",
	} {
		src, _ := SourceOf(address, "/Users/you", "/Users/you")
		if got := src.Shown(); got != want {
			t.Errorf("%s: %s", address, got)
		}
	}
}

func TestAnUpdateToAVersionThatOnlyAnswersTakesTheRightToSendBack(t *testing.T) {
	rec := Record{Messages: &Sending{Credential: "c", Folders: []string{"web"}, Handling: HandlingTask, Task: "do it", From: Allowed{All: true}}}
	only := &manifest.Manifest{Messages: &manifest.Messages{Subscribe: []manifest.Take{{Kind: manifest.TakesMessage}}}}
	if s := Carry(rec, only).Messages; s == nil || len(s.Folders) != 0 || s.Handling != HandlingData || s.Task != "" || s.Credential != "c" || !s.From.All {
		t.Errorf("carried over: %+v", s)
	}
	if len(rec.Messages.Folders) != 1 {
		t.Error("the record it comes from was changed")
	}
	both := &manifest.Manifest{Messages: &manifest.Messages{Send: "news"}}
	if s := Carry(rec, both).Messages; len(s.Folders) != 1 || s.Task != "do it" {
		t.Errorf("one that still sends: %+v", s)
	}
}

func TestAVersionWithoutTheReportDropsWhatWasChosenForIt(t *testing.T) {
	rec := Record{Report: &manifest.ReportChoice{On: true, Every: time.Hour}}
	if got := Carry(rec, &manifest.Manifest{Report: &manifest.Reporting{Every: time.Minute}}); got.Report == nil || got.Report.Every != time.Hour {
		t.Errorf("a version with it: %+v", got.Report)
	}
	if got := Carry(rec, &manifest.Manifest{}); got.Report != nil {
		t.Errorf("a version without it: %+v", got.Report)
	}
}

func TestWhichAddressesAreOfThisComputer(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Skip(err)
	}
	short, _, _ := strings.Cut(host, ".")
	for address, want := range map[string]bool{"http://127.0.0.1:80/": true, "http://127.8.0.1/": true, "http://localhost:80": true, "http://LOCALHOST./": true, "http://dash.localhost/": true,
		"http://[::1]:80/": true, "http://[::ffff:127.0.0.1]/": true, "http://" + host + ":1/": true, "http://" + short + ".local/": true, "https://example.com/": false,
		"http://127.0.0.1.example.com/": false, "http://localhost.example.com/": false, "http://192.0.2.7/": false, "http://0177.0.0.1/": false, "http://0.0.0.0:80/": true, "http://[::]:80/": true, "": false} {
		if got := OnThisHost(address); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}
