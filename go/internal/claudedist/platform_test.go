package claudedist

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlatformNames(t *testing.T) {
	empty := t.TempDir()
	alpine := t.TempDir()
	touch(t, filepath.Join(alpine, "lib", "libc.musl-aarch64.so.1"))
	muslOnly := t.TempDir()
	touch(t, filepath.Join(muslOnly, "lib", "ld-musl-x86_64.so.1"))
	both := t.TempDir()
	touch(t, filepath.Join(both, "lib", "ld-musl-x86_64.so.1"))
	touch(t, filepath.Join(both, "lib64", "ld-linux-x86-64.so.2"))
	cases := []struct{ goos, goarch, root, want string }{
		{"darwin", "arm64", empty, "darwin-arm64"},
		{"darwin", "amd64", empty, "darwin-x64"},
		{"linux", "arm64", empty, "linux-arm64"},
		{"linux", "arm64", alpine, "linux-arm64-musl"},
		{"linux", "amd64", muslOnly, "linux-x64-musl"},
		{"linux", "amd64", both, "linux-x64"},
	}
	for _, c := range cases {
		got, err := platformFor(c.goos, c.goarch, c.root)
		if err != nil || got != c.want {
			t.Errorf("%s/%s: %q, %v; want %q", c.goos, c.goarch, got, err, c.want)
		}
	}
	for _, c := range [][2]string{{"windows", "amd64"}, {"linux", "386"}} {
		if _, err := platformFor(c[0], c[1], empty); err == nil {
			t.Errorf("%s/%s was named", c[0], c[1])
		}
	}
	if _, err := Platform(); err != nil {
		t.Errorf("this host: %v", err)
	}
}

func TestValidVersionAndOrder(t *testing.T) {
	for _, v := range []string{"2.1.330", "0.0.0", "10.0.1"} {
		if !ValidVersion(v) {
			t.Errorf("%q refused", v)
		}
	}
	for _, v := range []string{"", "2.1", "2.01.3", "v2.1.3", "../2.1.3", "2.1.3.partial"} {
		if ValidVersion(v) {
			t.Errorf("%q accepted", v)
		}
	}
	order := []string{"1.9.9", "2.1.9", "2.1.10", "2.1.330", "10.0.0"}
	for i := range order {
		for j := range order {
			if got := versionLess(order[i], order[j]); got != (i < j) {
				t.Errorf("%s < %s = %v", order[i], order[j], got)
			}
		}
	}
}

func TestPlainNames(t *testing.T) {
	for _, n := range []string{"claude", "claude.exe", "claude_2-x"} {
		if !plainName(n) {
			t.Errorf("%q refused", n)
		}
	}
	for _, n := range []string{"", ".claude", "-claude", "a/b", "..", "c laude"} {
		if plainName(n) {
			t.Errorf("%q accepted", n)
		}
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
