package ipc

import (
	"strings"
	"testing"
)

func TestSpecAtIsTheDeepestFolderThatHoldsThePlace(t *testing.T) {
	t.Parallel()
	specs := []LaunchSpec{{Folder: "web", Cwd: "/srv/web"}, {Folder: "api", Cwd: "/srv/web/api/"}, {Folder: "none"}}
	for dir, want := range map[string]string{"/srv/web": "web", "/srv/web/": "web", "/srv/web/api/x": "api", "/srv/web/apis": "web",
		"/srv/webs": "", "/srv": "", "/": ""} {
		if s, ok := SpecAt(specs, dir); s.Folder != want || ok != (want != "") {
			t.Errorf("%s: %q, want %q", dir, s.Folder, want)
		}
	}
	if s, ok := SpecAt(specs, "/link", "/srv/web/src"); !ok || s.Folder != "web" {
		t.Errorf("a link's target: %q", s.Folder)
	}
	if s, ok := SpecAt([]LaunchSpec{{Folder: "all", Cwd: "/"}}, "/x"); !ok || s.Folder != "all" {
		t.Errorf("under the root: %q", s.Folder)
	}
}

func TestAnExtensionsServiceIsNoFolder(t *testing.T) {
	key := ExtensionKey("pinger")
	if name, ok := ExtensionOf(key); !ok || name != "pinger" {
		t.Fatalf("%s is read as %q, %v", key, name, ok)
	}
	if _, ok := ExtensionOf("web"); ok {
		t.Error("a folder is read as an extension")
	}
	specs := []LaunchSpec{{Folder: key, Cwd: "/data/extensions/pinger/data"}, {Folder: "web", Cwd: "/data"}}
	if sp, ok := SpecAt(specs, "/data/extensions/pinger/data/x"); !ok || sp.Folder != "web" {
		t.Errorf("the place is taken for %q", sp.Folder)
	}
}

func TestOutputEndIsTheEndOfOneRun(t *testing.T) {
	out := Message{Stdout: []byte("a1\nb1\nb2\nc1\n"), Stderr: []byte(""),
		Runs: []OutputRun{{PID: 1, Stdout: 0}, {PID: 2, Stdout: 3}, {PID: 3, Stdout: 9}}}
	if got := OutputEnd(out, 2); got != "b1\nb2" {
		t.Errorf("the run of pid 2 ends %q", got)
	}
	if got := OutputEnd(out, 0); got != "c1" {
		t.Errorf("the last run ends %q", got)
	}
	out.Stderr = []byte("e")
	out.Runs = nil
	if got := OutputEnd(out, 0); got != "e" {
		t.Errorf("standard error comes first: %q", got)
	}
	long := strings.Repeat("x", 600) + "\n" + strings.Repeat("y", 600) + "\n" + "z"
	if got := OutputEnd(Message{Stdout: []byte(long)}, 0); got != strings.Repeat("y", 600)+"\nz" {
		t.Errorf("a long end is not cut at a line: %d bytes", len(got))
	}
}
