package selfupdate

import (
	"os"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/releases"
)

// offline has nothing answer where the release site was: a port that nothing
// listens on, since that of a closed site may be given to another test's.
func (e *env) offline() {
	e.T.Helper()
	e.siteAt("http://127.0.0.1:1")
}

// siteAt has the releases read from the site at base from now on.
func (e *env) siteAt(base string) {
	e.T.Helper()
	cfg := e.m.site
	cfg.APIBase, cfg.DownloadBase = base, base
	src, err := e.m.source(cfg)
	if err != nil {
		e.T.Fatal(err)
	}
	e.m.src = src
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
