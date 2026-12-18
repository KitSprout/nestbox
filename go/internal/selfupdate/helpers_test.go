package selfupdate

import (
	"testing"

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
