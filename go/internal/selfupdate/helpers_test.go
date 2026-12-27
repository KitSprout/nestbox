package selfupdate

import (
	"testing"

	"nestbox/internal/clocktest"
	"nestbox/internal/coretest"
	"nestbox/internal/releases"
)

func mustSource(t *testing.T, cfg releases.Config) *releases.Source {
	t.Helper()
	s, err := releases.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// contentsOf is what the release that i describes signs about itself.
func contentsOf(i releases.Info) releases.Contents {
	return releases.Contents{Release: releases.Release{Version: i.Version}, Info: &i}
}

// clockOf is a clock at the time every test's host starts with.
func clockOf(t *testing.T) *coretest.Harness {
	t.Helper()
	return &coretest.Harness{T: t, Clock: clocktest.New(coretest.Start)}
}
