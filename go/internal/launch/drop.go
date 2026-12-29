package launch

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/opened"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
)

// The test build's way to have a session opened, which nothing else asks for yet: each
// <name>.open in a folder is one request, which is taken by renaming it <name>.taken;
// what came of it is written to <name>.result. A release never sets the folder.

// WithRequests makes the module open the sessions that are asked for in dir.
func WithRequests(dir string) Option { return func(o *Options) { o.requests = dir } }

// requestLook is how often the folder is read.
const requestLook = 200 * time.Millisecond

// openingResult is what came of a request.
type openingResult struct {
	Address string `json:"address,omitempty"`
	ID      string `json:"id,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Code    string `json:"code,omitempty"`
}

func (m *Module) readRequests() {
	if m.opts.requests == "" {
		return
	}
	core.Go(m.c, "launch.requests", lookTimeout, m.opts.requests, takeRequests, func(asked map[string]opened.Request, _ error) {
		for name, r := range asked {
			m.openSession(r, func(s opened.Session, err error) {
				res := openingResult{Address: s.Address, ID: s.ID, PID: s.PID}
				if err != nil {
					res.Code = logx.CodeOf(err)
				}
				b, _ := json.Marshal(res)
				_ = os.WriteFile(name+".part", b, 0o600)
				_ = os.Rename(name+".part", name+".result")
			})
		}
		m.c.At(m.c.Now().Add(requestLook), core.Act, "launch_requests", m.readRequests)
	})
}

func takeRequests(_ context.Context, dir string) (map[string]opened.Request, error) {
	files, err := fsx.Match(dir, "*.open")
	out := map[string]opened.Request{}
	for _, f := range files {
		name := strings.TrimSuffix(f, ".open")
		b, err := os.ReadFile(f)
		var r struct{ Folder, Words, Line string }
		if err == nil && json.Unmarshal(b, &r) == nil && os.Rename(f, name+".taken") == nil {
			out[name] = opened.Request{Folder: r.Folder, Words: r.Words, Line: func(time.Time) string { return r.Line }}
		}
	}
	return out, err
}
