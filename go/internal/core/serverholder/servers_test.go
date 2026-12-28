package serverholder

import (
	"slices"
	"testing"

	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
)

// asked is a holder of web's server that notes what it is asked and does nothing.
type asked struct{ list []string }

func (a *asked) Holds(folder string) bool             { return folder == "web" }
func (a *asked) Parent() int                          { return 700 }
func (a *asked) Connect(func(ipc.ServiceProc)) []Held { return nil }
func (a *asked) Start(s ipc.LaunchSpec)               { a.list = append(a.list, "start "+s.Name) }
func (a *asked) Stop(folder string)                   { a.list = append(a.list, "stop "+folder) }
func (a *asked) Restart(s ipc.LaunchSpec)             { a.list = append(a.list, "restart "+s.Name) }
func (a *asked) Output(_ string, done func(Output))   { done(Output{}) }

func (a *asked) want(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(a.list, want) {
		t.Errorf("asked %q, want %q", a.list, want)
	}
	a.list = nil
}

func TestWhatAnOrderOfAModuleBecomesForAnotherHolder(t *testing.T) {
	table, other, held, posted := facts.NewTable(), &asked{}, false, 0
	first := false
	d := New(Options{Facts: &table.Facts, Keeper: Keeper{PID: 77, Send: func(m ipc.Message, _ func(ipc.Message)) { t.Errorf("the keeper was sent %+v", m) }},
		Other: other, Held: func(ipc.Service) bool { return held }, First: func() bool { return first }, Post: func(f func()) { posted++; f() }})
	web := ipc.Folder("web")
	tell := func(state string) {
		p := ipc.ServiceProc{Service: web, State: state}
		table.SetOf(facts.FactService, web, p)
		if !d.Told(p) {
			t.Fatal("web is not the other holder's")
		}
	}
	table.Apply(facts.SetEnabled("web", true))

	d.Start("web")
	if d.Want([]ipc.LaunchSpec{{Service: web}}, nil) {
		t.Error("wanted before the hello")
	}
	other.want(t)
	d.Open()
	d.Restart("web")
	other.want(t) // there is no launch spec
	table.SetOf(facts.FactSpec, web, ipc.LaunchSpec{Service: web, SpecID: "a"})
	d.Restart("web")
	other.want(t, "start web") // it did not run
	tell(ipc.StateStopped)     // told before it was asked
	d.Start("web")
	other.want(t)
	d.Restart("web")
	d.Start("web")
	other.want(t, "restart web")
	tell(ipc.StateRunning)
	d.Start("web")
	other.want(t)
	tell(ipc.StateBackoff) // its holder starts it again
	d.Start("web")
	other.want(t)
	d.Stop("web")
	d.Stop("web")
	tell(ipc.StateRunning) // the same
	d.Stop("web")
	other.want(t, "stop web")
	tell(ipc.StateStopped)
	d.Stop("web")
	other.want(t)
	first = true
	d.Start("web")
	if d.Want([]ipc.LaunchSpec{{Service: web, SpecID: "b"}}, nil) {
		t.Error("wanted while the first service after a switch is awaited")
	}
	other.want(t)
	first = false
	held = true
	d.Start("web")
	d.Restart("web")
	other.want(t)
	held = false
	table.Apply(facts.SetEnabled("web", false))
	d.Start("web")
	other.want(t)

	d.Output("web", func(Output) {})
	if posted != 1 {
		t.Errorf("an answer came to the loop %d times", posted)
	}
	if d.OfKeeper("web") || !d.OfKeeper("api") || d.KeeperHolds(web) || !d.KeeperHolds(ipc.Extension("web")) || d.Told(ipc.ServiceProc{Service: ipc.Extension("web")}) {
		t.Error("an extension named as the folder is taken for it")
	}
	for pid, want := range map[int]bool{0: false, 77: true, 700: true, 5: false} {
		if d.Parent(pid) != want {
			t.Errorf("the process %d is a parent of servers: %v", pid, !want)
		}
	}
	if (&Desk{Servers{}}).Parent(0) {
		t.Error("with no keeper known, no process is one")
	}
}
