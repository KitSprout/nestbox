package sysservice

import (
	"context"
	"sync"
)

// Fake is a Service that touches nothing, for tests of the code that drives a
// service. It keeps the calls made and the state a real one would have.
type Fake struct {
	mu     sync.Mutex
	Calls  []string // "install", "start", "remove", "running", "restart" in order
	Loaded bool     // what Running reports; Install and Start set it, Remove clears it
	Err    error    // returned by every call when set
}

var _ Service = (*Fake)(nil)

func (f *Fake) call(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, name)
	return f.Err
}

func (f *Fake) Install(context.Context, Spec) error {
	if err := f.call("install"); err != nil {
		return err
	}
	f.mu.Lock()
	f.Loaded = true
	f.mu.Unlock()
	return nil
}

func (f *Fake) Start(context.Context) error {
	if err := f.call("start"); err != nil {
		return err
	}
	f.mu.Lock()
	f.Loaded = true
	f.mu.Unlock()
	return nil
}

func (f *Fake) Remove(context.Context) error {
	if err := f.call("remove"); err != nil {
		return err
	}
	f.mu.Lock()
	f.Loaded = false
	f.mu.Unlock()
	return nil
}

func (f *Fake) Running(context.Context) (bool, error) {
	if err := f.call("running"); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Loaded, nil
}

func (f *Fake) Restart(context.Context) error { return f.call("restart") }
