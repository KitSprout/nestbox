package statefile

import (
	"encoding/json"
	"os"
	"slices"
	"sync"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

// Started keeps run/keeper-started.json: of each service the process of its last start,
// and a start that is under way, before its process has an id. run/keeper.json has a
// process only once the keeper's loop has come to it and the disk has the file; a keeper
// that is killed before leaves a service that this file alone tells of.
//
// Its writing waits for no disk. The system keeps what a killed program wrote, and after
// a loss of power none of the processes runs.
type Started struct {
	path     string
	mu       sync.Mutex
	last     map[ipc.Service]Process
	starting map[ipc.Service]Start
	owes     bool // the file is not what it should be: the last writing of it failed
}

// Start is a start under way: what tells the process it becomes.
type Start struct {
	ipc.Service
	Exe  string    `json:"exe"`
	Args []string  `json:"args"`
	Cwd  string    `json:"cwd"`
	At   time.Time `json:"at"`
}

// startedFile is the file; Processes has the form of run/keeper.json's.
type startedFile struct {
	Processes []Process `json:"processes"`
	Starting  []Start   `json:"starting"`
}

func NewStarted(path string) *Started {
	return &Started{path: path, last: map[ipc.Service]Process{}, starting: map[ipc.Service]Start{}}
}

// Begin writes down that the service of spec is about to be started.
func (s *Started) Begin(spec *ipc.LaunchSpec, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starting[spec.Service] = Start{Service: spec.Service, Exe: spec.Exe, Args: append([]string{}, spec.Args...), Cwd: spec.Cwd, At: at.UTC()}
	return s.write()
}

// Runs writes down that svc runs as p.
func (s *Started) Runs(svc ipc.Service, p Process) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.starting, svc)
	s.last[svc] = p
	return s.write()
}

// Failed takes back a start of svc that came to nothing.
func (s *Started) Failed(svc ipc.Service) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.starting, svc)
	return s.write()
}

// Owes says whether the file does not have all of it, since it could not be written.
func (s *Started) Owes() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.owes
}

// Settle writes the file if it is owed.
func (s *Started) Settle() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.owes {
		return nil
	}
	return s.write()
}

func (s *Started) write() error {
	err := s.put()
	s.owes = err != nil
	return err
}

func (s *Started) put() error {
	f := startedFile{Processes: []Process{}, Starting: []Start{}}
	for _, svc := range SortedServices(s.last) {
		f.Processes = append(f.Processes, s.last[svc])
	}
	for _, svc := range SortedServices(s.starting) {
		f.Starting = append(f.Starting, s.starting[svc])
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".new"
	if err := os.WriteFile(tmp, append(b, '\n'), layout.FileMode); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// ReadStarting is the list of the starts under way in the file at path; empty without
// the file or the list.
func ReadStarting(path string) []Start {
	var f startedFile
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &f) != nil {
		return nil
	}
	return slices.DeleteFunc(f.Starting, func(s Start) bool { return s.Exe == "" || s.Cwd == "" || s.At.IsZero() })
}
