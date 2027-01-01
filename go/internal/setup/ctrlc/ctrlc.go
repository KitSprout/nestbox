// Package ctrlc gives Ctrl+C a meaning of its own in each part of a command:
// what it ends in one, such as a wait, goes on in another.
package ctrlc

import (
	"context"
	"io"
	"os"
	"sync"
)

// Keys hands each Ctrl+C to the part of the command that began last and has not
// ended. A nil Keys never gives one.
type Keys struct {
	mu    sync.Mutex
	parts []*Part
}

// Part is a part of the command. A nil Part was never pressed in.
type Part struct {
	keys    *Keys
	on      func()
	free    func() // nil: nothing to free
	pressed bool
}

// Watch hands on what comes from events until stop is called. A nil among them
// is no Ctrl+C: once it is taken, what came before it has been handed on.
func Watch(events <-chan os.Signal) (k *Keys, stop func()) {
	k = &Keys{}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-events:
				if s != nil {
					k.press()
				}
			case <-done:
				return
			}
		}
	}()
	return k, func() { close(done) }
}

// press is one Ctrl+C. Another one in the same part changes nothing.
func (k *Keys) press() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.parts) == 0 {
		return
	}
	if p := k.parts[len(k.parts)-1]; !p.pressed {
		p.pressed = true
		if p.on != nil {
			p.on()
		}
	}
}

// Begin begins a part in which the first Ctrl+C calls on, which must not begin
// or end a part.
func (k *Keys) Begin(on func()) *Part {
	p := &Part{keys: k, on: on}
	if k != nil {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.parts = append(k.parts, p)
	}
	return p
}

// Context begins a part in which Ctrl+C ends the context. End frees it.
func (k *Keys) Context(parent context.Context) (context.Context, *Part) {
	ctx, cancel := context.WithCancel(parent)
	p := k.Begin(cancel)
	p.free = cancel
	return ctx, p
}

// Pressed says whether a Ctrl+C came in this part.
func (p *Part) Pressed() bool {
	if p == nil || p.keys == nil {
		return false
	}
	p.keys.mu.Lock()
	defer p.keys.mu.Unlock()
	return p.pressed
}

// End ends the part; the one it began in has the keys again.
func (p *Part) End() {
	if p != nil && p.free != nil {
		p.free()
	}
	if p == nil || p.keys == nil {
		return
	}
	p.keys.mu.Lock()
	defer p.keys.mu.Unlock()
	for i, q := range p.keys.parts {
		if q == p {
			p.keys.parts = append(p.keys.parts[:i], p.keys.parts[i+1:]...)
			break
		}
	}
}

// Writer lets a part's own words come between the command's, line by line.
type Writer struct {
	W  io.Writer
	mu sync.Mutex
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.W.Write(p)
}
