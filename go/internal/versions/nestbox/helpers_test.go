package nestbox

import (
	"os"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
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

// handed are the journals of the updates by themselves that the keeper was handed.
func (e *env) handed() (out []*switchlog.Journal) {
	for _, j := range e.Keeper.Given {
		if j.Kind == switchlog.KindRolling && j.Caller != switchlog.CallerInstall {
			out = append(out, j)
		}
	}
	return out
}

// returned has the update handed over last fail its trial: the keeper returned
// to this version, whose warden starts again.
func (e *env) returned() {
	e.T.Helper()
	all := e.handed()
	if len(all) == 0 {
		e.T.Fatal("no update was handed over")
	}
	j := all[len(all)-1].Clone()
	j.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "no hello", e.Clock.Now())
	coretest.PlantJournal(e.T, e.Layout, j)
	e.Restart()
}

// checkNow has a check by itself run now.
func (e *env) checkNow() {
	e.T.Helper()
	if !e.m.check(false) {
		e.T.Fatal("no check began")
	}
	e.Settle()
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
