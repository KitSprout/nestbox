// Package drop is the test build's way to hand messages to the inbox before
// any sending tool exists: each <name>.json in a folder is one request, taken
// by renaming it <name>.done, and its answer is written to <name>.result.
package drop

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/fsx"
)

// interval is how often the folder is read.
const interval = time.Second

// Start reads dir every interval from now on and answers each request with
// what write returns for it.
func Start(c core.Core, dir string, write func(Request) any) {
	c.At(c.Now().Add(interval), core.Act, "drop", func() {
		core.Go(c, "drop", 10*time.Second, dir, Take, func(list []Request, _ error) {
			for _, r := range list {
				r.Answer(write(r))
			}
			Start(c, dir, write)
		})
	})
}

// Request is one message dropped into the folder. Session and Folder name the
// writing session; Nestbox writes as nestbox instead.
type Request struct {
	Name        string   `json:"-"`
	Session     string   `json:"session,omitempty"`
	Folder      string   `json:"folder,omitempty"`
	Nestbox     bool     `json:"nestbox,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	To          string   `json:"to,omitempty"`
	Body        string   `json:"body"`
	Title       string   `json:"title,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	SourceMsgID string   `json:"source_msg_id,omitempty"`
}

// Take reads the folder's requests and renames each one taken.
func Take(_ context.Context, dir string) ([]Request, error) {
	names, err := fsx.Match(dir, "*.json")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []Request
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			continue
		}
		var d Request
		if json.Unmarshal(b, &d) != nil {
			continue
		}
		d.Name = strings.TrimSuffix(n, ".json")
		if os.Rename(n, d.Name+".done") == nil {
			out = append(out, d)
		}
	}
	return out, nil
}

// Answer writes the answer beside the request.
func (r Request) Answer(v any) {
	b, _ := json.Marshal(v)
	_ = os.WriteFile(r.Name+".result.tmp", b, 0o600)
	_ = os.Rename(r.Name+".result.tmp", r.Name+".result")
}
