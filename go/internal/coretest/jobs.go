package coretest

import (
	"slices"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/decl"
)

// Jobs is a module whose jobs a test begins and ends.
type Jobs struct {
	// Switches has a switch of versions that the journal names (Harness.SwitchGoesTo) be
	// one, for a test without the module of the versions.
	Switches bool

	c    core.Core
	runs []jobs.Job
}

// Name is the module's name.
func (*Jobs) Name() string { return "jobs" }

// Declare declares nothing.
func (*Jobs) Declare(*decl.Decl) {}

// Start contributes the jobs that run.
func (x *Jobs) Start(c core.Core) error {
	x.c = c
	c.Contribute(core.JobsUnderWay(func() []jobs.Job {
		if x.Switches && c.Facts().JobsWait() {
			return append(slices.Clone(x.runs), jobs.Job{Name: jobs.Switch})
		}
		return x.runs
	}))
	if x.Switches {
		c.On(core.OnFact(facts.FactSwitch, core.Act, func(facts.Change) { core.JobsChanged(c) }))
	}
	return nil
}

// Set begins the job called name, or ends it. The others hear of it in the loop.
func (x *Jobs) Set(name string, on bool) {
	x.runs = slices.DeleteFunc(slices.Clone(x.runs), func(j jobs.Job) bool { return j.Name == name })
	if on {
		x.runs = append(x.runs, jobs.Job{Name: name, Since: x.c.Now()})
	}
	core.JobsChanged(x.c)
}
