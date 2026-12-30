package ctrlc

import (
	"context"
	"os"
	"testing"

	"nestbox/internal/clocktest"
)

func TestThePartThatBeganLastHasTheKeys(t *testing.T) {
	t.Parallel()
	events := make(chan os.Signal)
	k, stop := Watch(events)
	defer stop()
	// Twice, as another one in the same part changes nothing; the nil is taken
	// once both have had their effect.
	press := func() {
		took := make(chan struct{})
		go func() { events <- os.Interrupt; events <- os.Interrupt; events <- nil; close(took) }()
		clocktest.Receive(t, "the keys to be taken", took)
	}
	press() // in no part

	all, whole := k.Context(context.Background())
	calls := 0
	on := k.Begin(func() { calls++ })
	press()
	if calls != 1 || !on.Pressed() || whole.Pressed() || all.Err() != nil {
		t.Errorf("in a part: called %d times, it %v, the whole %v", calls, on.Pressed(), whole.Pressed())
	}
	wait, waiting := k.Context(all)
	press()
	if wait.Err() == nil || !waiting.Pressed() || all.Err() != nil || calls != 1 {
		t.Error("a wait in it did not end alone")
	}
	waiting.End()
	on.End()
	press()
	if all.Err() == nil || !whole.Pressed() || calls != 1 || !on.Pressed() {
		t.Error("once the parts have ended the whole has them again")
	}
}

// Without keys nothing is pressed, and a part that never began has ended.
func TestWithoutKeys(t *testing.T) {
	t.Parallel()
	var k *Keys
	ctx, p := k.Context(context.Background())
	if p.Pressed() || ctx.Err() != nil {
		t.Error("it is pressed")
	}
	p.End()
	if ctx.Err() == nil {
		t.Error("the context is not freed")
	}
	var none *Part
	none.End()
	if none.Pressed() {
		t.Error("no part is pressed")
	}
}
