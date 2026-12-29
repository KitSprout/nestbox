package extension

import (
	"os"
	"strings"
	"testing"

	"nestbox/internal/manifest"
)

func TestTheAddressOfAPageIsMadeOfItsSettings(t *testing.T) {
	m, err := manifest.Parse([]byte(`{"interface": 2, "name": "dash", "version": "1.0.0", "brief": "b", "service": {"run": ["sh"], "channel": "stdio"},
		"settings": [{"key": "port", "ask": "P", "type": "number", "default": 8765}, {"key": "at", "ask": "A", "optional": true}], "page": {"url": "http://{settings.at}:{settings.port}/x"}}`), "")
	if err != nil {
		t.Fatal(err)
	}
	x := &Installed{Name: "dash", Manifest: m, Record: Record{Settings: map[string]string{}}, Stand: Stand{Page: "http://127.0.0.1:1/"}}
	for at, want := range map[string]string{"": "", "localhost": "http://localhost:8765/x", "me:pw@localhost": "", "a b": "", "[::1]": "http://[::1]:8765/x"} {
		if x.Record.Settings = map[string]string{"at": at}; at == "" {
			x.Record.Settings = nil
		}
		if got := x.PageURL(); got != want {
			t.Errorf("%q: %q, want %q", at, got, want)
		}
	}
	m.Page.URL = "" // then what its service said counts
	if got := x.PageURL(); got != "http://127.0.0.1:1/" {
		t.Errorf("said: %q", got)
	}
	m.Page = nil
	if got := x.PageURL(); got != "" {
		t.Errorf("without a page: %q", got)
	}
}

func TestWhichAddressesAreOfThisComputer(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Skip(err)
	}
	short, _, _ := strings.Cut(host, ".")
	for address, want := range map[string]bool{"http://127.0.0.1:80/": true, "http://127.8.0.1/": true, "http://localhost:80": true, "http://LOCALHOST./": true, "http://dash.localhost/": true,
		"http://[::1]:80/": true, "http://[::ffff:127.0.0.1]/": true, "http://" + host + ":1/": true, "http://" + short + ".local/": true, "https://example.com/": false,
		"http://127.0.0.1.example.com/": false, "http://localhost.example.com/": false, "http://192.0.2.7/": false, "http://0177.0.0.1/": false, "http://0.0.0.0:80/": true, "http://[::]:80/": true, "": false} {
		if got := OnThisHost(address); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}

// The manifest is refused before that; what is filled in holds to it all the same.
func TestNoSecretComesIntoTheAddressOfAPage(t *testing.T) {
	x := &Installed{Name: "dash", secrets: map[string]bool{"token": true}, Manifest: &manifest.Manifest{Page: &manifest.Page{URL: "http://127.0.0.1/{settings.token}"},
		Settings: []manifest.Setting{{Key: "token", Secret: true}}}}
	if got := x.PageURL(); got != "" {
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
	x := &Installed{Name: "dash", Dir: dir, Manifest: m, Failure: "no route", Record: Record{ServiceAsked: true},
		Stand: Stand{Health: HealthNote{Last: &Health{State: HealthProblem, Message: "signed out"}}, Service: ServiceNote{Ends: ServiceEnds, Mute: true, LastEnd: &RunEnd{ExitCode: &code}}}}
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
		if state, why := x.State(h); state != "problem" || why != c.want {
			t.Errorf("%s %q, want %q", state, why, c.want)
		}
		c.mend()
	}
}
