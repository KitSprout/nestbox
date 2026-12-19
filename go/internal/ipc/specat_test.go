package ipc

import "testing"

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
