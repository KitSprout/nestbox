package ipc

import (
	"slices"
	"strings"
	"testing"
)

// folders are the kinds of the folders' services, as a caller asks for them.
func folders(kind string) bool { return kind == KindEntry || kind == KindFolder }

func TestSpecAtIsTheDeepestFolderThatHoldsThePlace(t *testing.T) {
	t.Parallel()
	specs := []LaunchSpec{{Service: Folder("web"), Cwd: "/srv/web"}, {Service: Folder("api"), Cwd: "/srv/web/api/"}, {Service: Folder("none")}}
	for dir, want := range map[string]string{"/srv/web": "web", "/srv/web/": "web", "/srv/web/api/x": "api", "/srv/web/apis": "web",
		"/srv/webs": "", "/srv": "", "/": ""} {
		if s, ok := SpecAt(specs, folders, dir); s.Name != want || ok != (want != "") {
			t.Errorf("%s: %q, want %q", dir, s.Name, want)
		}
	}
	if s, ok := SpecAt(specs, folders, "/link", "/srv/web/src"); !ok || s.Name != "web" {
		t.Errorf("a link's target: %q", s.Name)
	}
	if s, ok := SpecAt([]LaunchSpec{{Service: Folder("all"), Cwd: "/"}}, folders, "/x"); !ok || s.Name != "all" {
		t.Errorf("under the root: %q", s.Name)
	}
}

// A folder and an extension can have one name: they stay two services, and only
// the folder's is found by a place.
func TestAnExtensionsServiceIsNoFolder(t *testing.T) {
	folder, ext := Folder("notes"), Extension("notes")
	if folder == ext {
		t.Fatal("a folder and an extension of one name are one service")
	}
	if _, ok := ext.Folder(); ok {
		t.Error("an extension's service is read as a folder's")
	}
	for _, short := range []string{"notes", "entry"} {
		if got, ok := Folder(short).Folder(); !ok || got != short {
			t.Errorf("%s is read as %q, %v", short, got, ok)
		}
	}
	if k := Folder("entry").Kind; k != KindEntry {
		t.Errorf("the entry's service is of the kind %q", k)
	}
	specs := []LaunchSpec{{Service: ext, Cwd: "/data/extensions/notes/data"}, {Service: Service{Kind: "run", Name: "7"}, Cwd: "/data/extensions/notes"},
		{Service: folder, Cwd: "/data"}}
	if sp, ok := SpecAt(specs, folders, "/data/extensions/notes/data/x"); !ok || sp.Service != folder {
		t.Errorf("the place is taken for %+v", sp.Service)
	}
}

func TestTheOrderOfServices(t *testing.T) {
	want := []Service{Folder("api"), Folder("entry"), Folder("ext-1"), Extension("api"), Extension("web"), {Kind: "run", Name: "7"}, Folder("extra"), Folder("web")}
	got := slices.Clone(want)
	slices.Reverse(got)
	if slices.SortFunc(got, CompareServices); !slices.Equal(got, want) {
		t.Errorf("sorted as %+v", got)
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
