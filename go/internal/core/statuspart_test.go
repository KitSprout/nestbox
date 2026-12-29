package core_test

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/coretest"
)

func TestStatusIsMadeFromTheContributorsInTheOrderTheyRegistered(t *testing.T) {
	first := &testModule{name: "first", start: func(c core.Core) error {
		c.Contribute(core.StatusPart(func(b *statusdoc.Builder) {
			b.Host("keeper", "ok", "keeper hello")
			b.Folder("web", "version", "2.1.350", "claude --version")
			b.UnreadFolder("web", "memory_mb", "process table", b.Now())
		}))
		return nil
	}}
	second := &testModule{name: "second", start: func(c core.Core) error {
		c.Contribute(core.StatusPart(func(b *statusdoc.Builder) {
			b.HostAt("login", "valid", "claude auth status", b.Now().Add(-time.Minute))
			b.Host("keeper", "down", "second opinion") // a field is given once
			b.Folder("entry", "version", "2.1.350", "claude --version")
		}))
		return nil
	}}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, first, second)
	doc := first.c.Status()
	if v := doc.Host["keeper"]; v.Value != "ok" || v.Source != "keeper hello" || !v.At.Equal(h.Clock.Now()) {
		t.Fatalf("keeper %+v", v)
	}
	if v := doc.Host["login"]; v.Value != "valid" || !v.At.Equal(h.Clock.Now().Add(-time.Minute)) {
		t.Fatalf("login %+v", v)
	}
	if v := doc.Folders["web"]["memory_mb"]; v.Value != nil || !v.Unread || v.Source != "process table" {
		t.Fatalf("unreadable value %+v", v)
	}
	if got := doc.FolderNames(); !slices.Equal(got, []string{"entry", "web"}) {
		t.Fatalf("folders %v", got)
	}
	if n := len(h.Logs.Find("core", "core.status", "status_field_twice", "")); n != 1 {
		t.Fatalf("%d lines about the field given twice", n)
	}
}

func TestStatusWithNoContributorIsEmpty(t *testing.T) {
	m := &testModule{name: "m"}
	coretest.New(t, coretest.Options{NoKeeper: true}, m)
	if doc := m.c.Status(); len(doc.Host) != 0 || len(doc.Folders) != 0 {
		t.Fatalf("%+v", doc)
	}
}
