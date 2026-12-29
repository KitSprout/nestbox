package channel

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/ipc"
)

const (
	// paceWait is the least time between two words to the keeper that lines of a channel
	// are dealt with. With as much as is on its way at a time (ipc.ExtChannelWindow) it is
	// the most lines a second that are taken from one program: 10,000.
	//
	//nestbox:fixed ext_channel_pace
	paceWait = 100 * time.Millisecond
	// loudWait is for how long a program is held back until its state says so, and for how
	// long the state says so after that.
	//
	//nestbox:fixed ext_channel_loud
	loudWait = 10 * time.Second
	// loudPause ends such a time: the program was not held back for so long.
	loudPause = 2 * time.Second
)

// flow is how far the lines of an extension's channel are dealt with, whichever run
// wrote them: the keeper lets only so many come without the word of it.
type flow struct {
	lines, bytes int // dealt with, and not said yet
	said         time.Time
	timer        *core.Timer
	// since and last are from and to when the program was held back; unasked is when it was
	// noted last that it acknowledged what does not wait for it.
	since, last, unasked time.Time
	loud                 bool
}

func (x *Channels) flowOf(name string) *flow {
	f := x.flows[name]
	if f == nil {
		f = &flow{}
		x.flows[name] = f
	}
	return f
}

// took notes that a line is dealt with, and gives the keeper the word by the half of what
// may be on its way, at the pace.
func (x *Channels) took(name string, bytes int) {
	f := x.flowOf(name)
	f.lines, f.bytes = f.lines+1, f.bytes+bytes
	if f.timer != nil || f.lines < ipc.ExtChannelWindow/2 && f.bytes < ipc.ExtWindowBytes/2 {
		return
	}
	if at := f.said.Add(paceWait); x.c.Now().Before(at) {
		f.timer = x.c.At(at, core.Act, "extensions.channel_pace", func() { x.sayTaken(name, f) })
		return
	}
	x.sayTaken(name, f)
}

func (x *Channels) sayTaken(name string, f *flow) {
	lines := f.lines
	f.timer, f.said, f.lines, f.bytes = nil, x.c.Now(), 0, 0
	x.c.Services().Keeper(ipc.Message{Type: ipc.TypeChannelTaken, Service: ipc.Extension(name), Lines: lines}, nil)
}

// held notes that the keeper did not read the program for a while: it writes more than is
// taken from it.
func (x *Channels) held(name string) {
	f, now := x.flowOf(name), x.c.Now()
	if f.since.IsZero() || now.Sub(f.last) > loudPause {
		f.since, f.loud = now, false
	}
	if f.last = now; !f.loud && now.Sub(f.since) >= loudWait {
		f.loud = true
		x.c.Log().Warn("extensions.channel", "no_pause", "a background service writes on its channel without a pause; it is held back", "extension", name)
	}
}

// quiet forgets for a new run that the one before was held back.
func (x *Channels) quiet(name string) {
	f := x.flowOf(name)
	f.since, f.last, f.loud = time.Time{}, time.Time{}, false
}

// Loud says whether the program of the extension name writes without a pause, so that it
// is held back.
func (x *Channels) Loud(name string) bool {
	f := x.flows[name]
	return f != nil && f.loud && x.of[name] != nil && x.c.Now().Sub(f.last) < loudWait
}
