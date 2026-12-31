package extensions

import (
	"errors"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/installed"
	"nestbox/internal/extensions/listing"
	"nestbox/internal/extensions/requests"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// connected is what the channels of the background services ask of the module.
type connected struct {
	*book
	requests *requests.Service
}

var errNoManifest = errors.New("its manifest does not read")

func (x connected) Config(name string) (*envelope.Config, int, error) {
	e := x.of(name)
	if e == nil || e.Manifest == nil || e.Manifest.Service == nil {
		return nil, 0, errNoManifest
	}
	var targets map[string][]extform.Target
	if err := x.c.Tx(func(tx *store.Tx) (err error) { targets, err = x.Targets(tx); return }); err != nil {
		return nil, 0, logx.Code(err, "db_read")
	}
	cfg, err := requests.ConfigOf(name, e.Manifest, x.delivers(name, e.Manifest, listing.ChoicesOf(e)), targets[name])
	return cfg, max(e.Manifest.Service.Window, 1), err
}

func (x connected) Answer(name string, asked []envelope.Envelope, done func([]envelope.Answer)) {
	x.requests.Channel(name, asked, done)
}

// saysWrite is how long what a run says of itself is kept in memory before it is written, so
// that one that says much writes little. Lost with the warden, it is said again.
const saysWrite = time.Second

// saidBy is what was said last by the extension name of the row r.
func (b *book) saidBy(name string, r extform.Row) extform.Says {
	if s, ok := b.said[name]; ok {
		return s
	}
	return r.Says
}

func (x connected) Says(name string, pid int, change func(*extform.Says)) {
	r, ok := x.row(name)
	if !ok {
		return
	}
	record, _ := x.c.Services().Record(ipc.Extension(name))
	last := x.saidBy(name, r)
	says := extform.Says{Run: pid, Began: record.Started}
	if last.Run == pid && last.Began.Equal(record.Started) {
		says = last
	}
	if change(&says); same(says, last) {
		return
	}
	_, waits := x.said[name]
	x.said[name] = says
	if waits {
		return
	}
	x.c.At(x.c.Now().Add(saysWrite), core.Act, "extensions.says", func() {
		says := x.said[name]
		delete(x.said, name)
		if err := x.keep(name, func(r *extform.Row) { r.Says = says }); err != nil {
			x.c.Log().WarnErr("extensions.says", err, "what an extension says of itself could not be kept", "extension", name)
		}
	})
}

// same says whether nothing differs but the time at which the same was said again.
func same(a, b extform.Says) bool {
	return a.Run == b.Run && a.Began.Equal(b.Began) && a.Page == b.Page && (a.Health == nil) == (b.Health == nil) &&
		(a.Health == nil || a.Health.State == b.Health.State && a.Health.Message == b.Health.Message)
}

func (x connected) Opened(name string) { x.c.Notify(installed.NotifyOpened, name) }

// Carry hands something to the extension name over the channel of its background service,
// where that is what takes it: false where a program is run for it, as while the user keeps
// the service off.
func (b *book) Carry(name, id string, form func(number int) (envelope.Envelope, error), limit func(m *manifest.Manifest) time.Duration, done func(extform.Outcome)) bool {
	x := b.of(name)
	if b.channels == nil || x == nil || x.Problem != "" || !x.OverChannel() {
		return false
	}
	e, err := form(x.Manifest.Interface)
	if err != nil {
		done(extform.Outcome{End: extform.Fault, Reason: err.Error()})
		return true
	}
	b.channels.Hand(name, e, limit(x.Manifest), done)
	return true
}

// Taking is how the extension name takes the items of the inbox.
func (b *book) Taking(name string) (t installed.Taking, known bool) {
	x := b.of(name)
	if x == nil || x.Problem != "" || x.Manifest == nil || x.Manifest.Interface < 2 || x.Manifest.Messages == nil {
		return t, false
	}
	t.Subscribe, t.Channel = x.Manifest.Messages.Subscribe, x.OverChannel()
	t.Off = !t.Channel && x.HasChannel()
	if t.Channel && b.channels != nil { // none are followed while the modules start
		t.Room = min(b.channels.Room(name), max(x.Manifest.Service.Window, 1))
	}
	return t, true
}

func (b *book) PolledBy(give func(name string, asks installed.Poll, done func([]envelope.Envelope, error))) {
	b.polled = give
}

// Polled gives done what the extension name asks for of the inbox.
func (b *book) Polled(name string, asks installed.Poll, done func([]envelope.Envelope, error)) {
	if b.polled == nil {
		done(nil, nil)
		return
	}
	b.polled(name, asks, done)
}
