package core_test

import (
	"context"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/store"
)

// A warden that ends, asked by the keeper or by a module, says so while its database can
// still be written to.
func TestAWardenThatEndsSaysSoBeforeItsDatabaseIsClosed(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(c core.Core, stop func()){
		"stopped by the keeper": func(_ core.Core, stop func()) { stop() },
		"asked by a module":     func(c core.Core, stop func()) { c.Exit(); stop() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			told, wrote := 0, error(nil)
			m := &testModule{name: "ends"}
			m.start = func(c core.Core) error {
				c.On(core.OnNotify(core.NotifyEnding, core.Act, func(any) {
					told++
					wrote = c.Tx(func(*store.Tx) error { return nil })
				}))
				return nil
			}
			h := coretest.New(t, coretest.Options{}, m)
			ctx, stop := context.WithCancel(t.Context())
			end(m.c, stop)
			if err := h.W.Run(ctx); err != nil || told != 1 || wrote != nil {
				t.Errorf("told %d times, writing then: %v, the end: %v", told, wrote, err)
			}
		})
	}
}
