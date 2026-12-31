package extform

import (
	"testing"
	"time"

	"nestbox/internal/coretest/extdir"
	"nestbox/internal/manifest"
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

func TestAnUpdateToAVersionThatOnlyAnswersTakesTheRightToSendBack(t *testing.T) {
	rec := Record{Messages: &Sending{Credential: "c", Folders: []string{"web"}, Handling: HandlingTask, Task: "do it", From: Allowed{All: true}}}
	only := &manifest.Manifest{Messages: &manifest.Messages{Subscribe: []manifest.Take{{Kind: manifest.TakesMessage}}}}
	if s := Carry(rec, only).Messages; s == nil || len(s.Folders) != 0 || s.Handling != HandlingData || s.Task != "" || s.Credential != "c" || !s.From.All {
		t.Errorf("carried over: %+v", s)
	}
	if len(rec.Messages.Folders) != 1 {
		t.Error("the record it comes from was changed")
	}
	rec.Messages.Events = map[string]bool{"disk_low": false, "folder_down": false}
	rings := &manifest.Manifest{Messages: &manifest.Messages{Subscribe: []manifest.Take{{Kind: manifest.TakesEvent, Code: []string{"disk_low", "memory_low"}}}}}
	if on := Carry(rec, rings).Messages.Events; len(on) != 2 || on["disk_low"] || !on["memory_low"] {
		t.Errorf("its events: %v", on)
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
