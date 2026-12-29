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
		"http://127.0.0.1.example.com/": false, "http://localhost.example.com/": false, "http://192.0.2.7/": false, "http://0177.0.0.1/": false, "": false} {
		if got := OnThisHost(address); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}
