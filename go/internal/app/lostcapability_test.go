package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/capabilities"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/login"
	"nestbox/internal/status"
)

const (
	endedV = "2.1.359"
	freshV = "2.1.360"
)

// versionHost has its services run a Claude Code of the data location, and says
// which versions there are, as the module of the versions does.
type versionHost struct {
	c     core.Core
	inUse string
}

func (m *versionHost) Name() string       { return "versionhost" }
func (m *versionHost) Declare(*decl.Decl) {}
func (m *versionHost) Start(c core.Core) error {
	m.c = c
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd = c.Layout().ClaudeExe(m.inUse), "/p/"+folder
	}))
	c.Publish(facts.SetClaudeInUse(m.inUse))
	c.At(c.Now(), core.Act, "versions", func() {
		c.Notify(core.NotifyClaudeVersions, []core.ClaudeVersion{{Version: endedV, Usable: true}, {Version: freshV, Usable: true}})
	})
	return nil
}

// loginSays is a Claude Code that answers as its version does: what its login status
// prints is read by the program's own reader.
type loginSays struct {
	*coretest.FakeClaude
	json string
}

func (c loginSays) Short(ctx context.Context, args ...string) (claudecli.Printed, error) {
	if strings.Join(args, " ") == "auth status --json" {
		return claudecli.Printed{Stdout: []byte(c.json)}, nil
	}
	return c.FakeClaude.Short(ctx, args...)
}

func (c loginSays) Login(context.Context) (claudecli.Auth, error) {
	l, err := claudetext.ParseLogin([]byte(c.json))
	return claudecli.Auth{LoggedIn: l.LoggedIn, Method: l.Method, Later: l.Ends, EmailHash: "e", OrgHash: "o",
		HasEnds: l.HasEnds, HasAccount: l.HasAccount}, err
}

func (c loginSays) LoginWindow(ctx context.Context, a claudecli.Auth) (claudecli.Auth, error) {
	p, err := c.FakeClaude.Short(ctx, "auth", "status", "--text")
	if err != nil {
		return a, err
	}
	early, later := claudetext.ParseLoginWindow(string(p.Stdout), time.UTC)
	a.Earlier, a.HasEarly = early, claudetext.HasEarlyEnd(p.Stdout, a.Later != nil, time.UTC)
	if a.Later == nil {
		a.Later = later
	}
	return a, nil
}

// A new version of Claude Code whose login status no longer names the end of the
// login: it is used, one event says so in the user's words, the full status lists it,
// and the end comes from the text. Back on the version before nothing is listed.
func TestAVersionThatNoLongerNamesTheEndOfTheLogin(t *testing.T) {
	const whole = `{"loggedIn": true, "authMethod": "claude.ai", "loginExpiresAt": "2027-01-30T10:00:00Z", "email": "sam@example.com", "orgId": "org-1"}`
	says := map[string]string{endedV: whole, freshV: strings.Replace(whole, "loginExpiresAt", "endsAt", 1)}
	claude := func(exe string) loginSays {
		v := filepath.Base(filepath.Dir(exe))
		return loginSays{coretest.NewFakeClaude(v), says[v]}
	}
	host := &versionHost{inUse: endedV}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, host, status.New(),
		&anew{name: capabilities.Name, mk: func() core.Module {
			return capabilities.New(capabilities.WithClaude(func(_ core.Core, exe string) (claudecheck.Program, error) { return claude(exe), nil }))
		}},
		&anew{name: login.Name, mk: func() core.Module {
			return login.New(login.WithClaude(func(_ core.Core, exe string, _ []string) (claudecli.Claude, error) { return claude(exe), nil }))
		}})
	look := func(when string, after time.Duration, listed string, told int, ends string) {
		t.Helper()
		h.Advance(after)
		b, err := json.Marshal(status.Build(host.c))
		if err != nil {
			t.Fatal(err)
		}
		var doc status.Doc
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		text := status.Text(doc, time.UTC)
		if got := strings.Contains(text, "Claude Code lacks"); got != (listed != "") || !strings.Contains(text, listed) {
			t.Errorf("%s: the full status:\n%s", when, text)
		}
		if !strings.Contains(text, ends) {
			t.Errorf("%s: want the end %q in:\n%s", when, ends, text)
		}
		if evs := h.EventsOf("claude_capability_lost"); len(evs) != told {
			t.Errorf("%s: %d events, want %d: %+v", when, len(evs), told, evs)
		} else if told > 0 && !strings.HasPrefix(evs[0].What, "Claude Code "+freshV+" no longer gives the time by which your login ends, so ") {
			t.Errorf("%s: told %q", when, evs[0].What)
		}
	}
	const listed = "the time by which your login ends, so the day that Claude Code's text gives is used"
	look("before", time.Second, "", 0, "2027-01-30 10:00")
	host.inUse = freshV
	host.c.Publish(facts.SetClaudeInUse(freshV))
	host.c.Services().InvalidateSpecs()
	h.Settle()
	for _, f := range []string{core.EntryFolder, "web"} {
		h.Keeper.Exit(f, 0)
	}
	look("the new version", 61*time.Minute, listed, 1, "2027-01-30")
	h.Restart()
	look("the next warden", time.Second, listed, 1, "2027-01-30")
	host.inUse = endedV
	host.c.Publish(facts.SetClaudeInUse(endedV))
	look("back", time.Second, "", 1, "2027-01-30")
}
