package listing

import (
	"os"
	"testing"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

func TestTheAddressOfAPageIsMadeOfItsSettings(t *testing.T) {
	m, err := manifest.Parse([]byte(`{"interface": 2, "name": "dash", "version": "1.0.0", "brief": "b", "service": {"run": ["sh"], "channel": "stdio"},
		"settings": [{"key": "port", "ask": "P", "type": "number", "default": 8765}, {"key": "at", "ask": "A", "optional": true}], "page": {"url": "http://{settings.at}:{settings.port}/x"}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	x := &extform.Installed{Name: "dash", Manifest: m, Record: extform.Record{Settings: map[string]string{}}, Stand: extform.Stand{Page: "http://127.0.0.1:1/"}}
	for at, want := range map[string]string{"": "", "localhost": "http://localhost:8765/x", "me:pw@localhost": "", "a b": "", "[::1]": "http://[::1]:8765/x"} {
		if x.Record.Settings = map[string]string{"at": at}; at == "" {
			x.Record.Settings = nil
		}
		if got := PageURL(x); got != want {
			t.Errorf("%q: %q, want %q", at, got, want)
		}
	}
	m.Page.URL = "" // then what its service said counts
	if got := PageURL(x); got != "http://127.0.0.1:1/" {
		t.Errorf("said: %q", got)
	}
	m.Page = nil
	if got := PageURL(x); got != "" {
		t.Errorf("without a page: %q", got)
	}
}

// The manifest is refused before that; what is filled in holds to it all the same.
func TestNoSecretComesIntoTheAddressOfAPage(t *testing.T) {
	x := extform.Told("", "", "dash", extform.Row{}, "", []string{"token"})
	x.Manifest = &manifest.Manifest{Page: &manifest.Page{URL: "http://127.0.0.1/{settings.token}"}, Settings: []manifest.Setting{{Key: "token", Secret: true}}}
	if got := PageURL(x); got != "" {
		t.Errorf("%q", got)
	}
}

func TestTheReasonIsTheFirstByHowMuchItHoldsUp(t *testing.T) {
	dir := t.TempDir()
	text := `{"interface": 2, "name": "dash", "version": "1.0.0", "brief": "b", "service": {"run": ["sh"], "channel": "stdio"},
		"commands": [{"name": "go", "kind": "query", "brief": "b", "run": ["./gone.sh"]}]}`
	if err := os.WriteFile(dir+"/"+manifest.File, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	h := manifest.ThisHost("0.5.0")
	m, err := manifest.Load(dir, h)
	if err != nil {
		t.Fatal(err)
	}
	code := 1
	x := &extform.Installed{Name: "dash", Dir: dir, Manifest: m, Failure: "no route", Record: extform.Record{ServiceAsked: true},
		Stand: extform.Stand{Health: extform.HealthNote{Last: &extform.Health{State: extform.HealthProblem, Message: "signed out"}}, Service: extform.ServiceNote{Ends: ServiceEnds, Mute: true, LastEnd: &extform.RunEnd{ExitCode: &code}}}}
	for _, c := range []struct {
		want string
		mend func()
	}{
		{"its background service keeps ending: exit code 1", func() { x.Stand.Service.Ends = 0 }},
		{"its background service does not answer on its channel", func() { x.Stand.Service.Mute = false }},
		{"signed out", func() { x.Stand.Health.Last = nil }},
		{"a message could not be handed to it: no route", func() { x.Failure = "" }},
		{"gone.sh is missing", func() {}},
	} {
		if state, why := State(x, h); state != "problem" || why != c.want {
			t.Errorf("%s %q, want %q", state, why, c.want)
		}
		c.mend()
	}
}
