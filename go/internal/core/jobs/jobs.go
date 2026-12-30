// Package jobs holds the jobs that may not be cut short: their names, and which of them each
// module says are under way.
package jobs

import (
	"slices"
	"strings"
	"time"
)

// The jobs, by the names an answer gives them (core.Call.Wait).
const (
	LoginRenewal = "login_renewal"
	Backup       = "backup"
	UsageRead    = "usage_read"
	// Switch is a switch of versions, or a new version on trial.
	Switch = "switch"
)

// Notify is sent, with the name of the module whose it is, after one began or ended.
const Notify = "jobs"

// Job is one that is under way, and since when.
type Job struct {
	Name  string
	Since time.Time
}

// Book is what the modules contribute.
type Book struct {
	parts []part
	after map[string][]string // by module, the actions of its that wait for none
}

type part struct {
	module string
	fn     func() []Job
}

// Add has fn say which of the module's jobs are under way.
func (b *Book) Add(module string, fn func() []Job) { b.parts = append(b.parts, part{module, fn}) }

// AfterOthers has the restarts that the module orders for when a service is idle wait for
// the end of every other module's jobs too, but for the actions named.
func (b *Book) AfterOthers(module string, but ...string) {
	if b.after == nil {
		b.after = map[string][]string{}
	}
	b.after[module] = but
}

// Holds says whether such a restart of the module, with the action called name, waits now.
func (b *Book) Holds(module, name string) bool {
	but, waits := b.after[module]
	return waits && !(name != "" && slices.Contains(but, name)) && len(b.Beside(module)) > 0
}

// Beside are the jobs under way of every module but this one, by their names.
func (b *Book) Beside(module string) []Job {
	var out []Job
	for _, p := range b.parts {
		if p.module != module {
			out = append(out, p.fn()...)
		}
	}
	slices.SortStableFunc(out, func(a, b Job) int { return strings.Compare(a.Name, b.Name) })
	return out
}
