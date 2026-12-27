package selfupdate

import (
	"os"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/releases"
)

func mustSource(t testing.TB, cfg releases.Config) *releases.Source {
	t.Helper()
	s, err := releases.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// offline has nothing answer where the release site was: a port that nothing
// listens on, since that of a closed site may be given to another test's.
func (e *env) offline() {
	e.T.Helper()
	cfg := e.m.site
	cfg.APIBase, cfg.DownloadBase = "http://127.0.0.1:1", "http://127.0.0.1:1"
	cfg.Clock, cfg.Log = e.m.c.Clock(), e.m.c.Log()
	e.m.src = mustSource(e.T, cfg)
}

// sweep has the versions that nothing needs deleted, gone among them; "" where
// none is to go. A program that another test starts at this moment holds a copy
// of the lock's file until it runs, and nothing is swept then: it is asked again.
func (e *env) sweep(gone string) {
	e.T.Helper()
	for range 50 {
		e.w.c.Notify(core.NotifySweep, nil)
		e.Settle()
		if gone == "" {
			return
		}
		if _, err := os.Stat(e.Layout.NestboxDir(gone)); err != nil {
			return
		}
		_ = clock.Sleep(e.T.Context(), clock.Real(), time.Millisecond)
	}
}

// contentsOf is what the release that i describes signs about itself.
func contentsOf(i releases.Info) releases.Contents {
	return releases.Contents{Release: releases.Release{Version: i.Version}, Info: &i}
}
