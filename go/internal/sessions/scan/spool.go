package scan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Spooled is one spool file as the hook program writes it,
// run/spool/<id>.json.
type Spooled struct {
	V         int             `json:"v"`
	ID        string          `json:"id"`
	Event     string          `json:"event"`
	T         time.Time       `json:"t"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Ancestors []struct {
		PID       int       `json:"pid"`
		PPID      int       `json:"ppid"`
		Start     time.Time `json:"start"`
		Run       string    `json:"run,omitempty"` // absent in those of an earlier version
		BackendID string    `json:"backend_id,omitempty"`
		Claude    bool      `json:"claude,omitempty"` // absent in those of an earlier version
	} `json:"ancestors,omitempty"`
}

// SpoolFile is one file read from the spool; Bad when it cannot be read as
// a signal.
type SpoolFile struct {
	Path   string
	Signal Spooled
	Bad    bool
}

// ReadSpoolDir reads every signal file of the spool, oldest signal first.
// It runs in a worker: files only.
func ReadSpoolDir(dir string) ([]SpoolFile, error) {
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []SpoolFile
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || strings.HasPrefix(n, ".") || !strings.HasSuffix(n, ".json") {
			continue
		}
		f := SpoolFile{Path: filepath.Join(dir, n)}
		b, err := os.ReadFile(f.Path)
		if err != nil || json.Unmarshal(b, &f.Signal) != nil || f.Signal.Event == "" {
			f.Bad = true
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Signal.T.Before(out[j].Signal.T) })
	return out, nil
}
