package sysservice

import (
	"context"
	"errors"
	"testing"
)

func TestFakeKeepsStateAndCalls(t *testing.T) {
	f := &Fake{}
	ctx := context.Background()
	_ = f.Install(ctx, Spec{})
	if ok, _ := f.Running(ctx); !ok {
		t.Fatal("installed is running")
	}
	_ = f.Restart(ctx)
	_ = f.Remove(ctx)
	if ok, _ := f.Running(ctx); ok || len(f.Calls) != 5 {
		t.Fatal(f.Calls)
	}
	f.Err = errors.New("x")
	if f.Install(ctx, Spec{}) == nil || f.Loaded {
		t.Fatal("an error leaves the state")
	}
}
