package extcmd

import (
	"os"
	"strings"
	"testing"
)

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
