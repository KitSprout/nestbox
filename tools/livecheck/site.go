package main

// A release site of the run's own, on 127.0.0.1 alone: the list of the releases API and the
// files of both versions, signed by a key made for this run. nestbox takes a release from
// it as from the official one. Only a build for tests can be told of another site, by
// variables that name it and its key.

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
)

const siteRepo = "livecheck/nestbox"

// siteReads are the stored forms that both versions read, as each says in its release.json:
// a build with other forms does not go back and forth on the data as it is.
var siteReads = map[string]int{"database": 2, "settings": 2, "switch": 1, "backup_set": 1, "spool": 1, "session_backup": 1}

type releaseSite struct {
	url, key string
	files    map[string]map[string][]byte // by version and name
	srv      *http.Server
}

// startSite serves the executables as the releases of their versions. A host comes from
// one to the other with its services running.
func startSite(exes map[string]string, lowest string) (*releaseSite, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	s := &releaseSite{key: base64.StdEncoding.EncodeToString(pub), files: map[string]map[string][]byte{}}
	for version, exe := range exes {
		b, err := os.ReadFile(exe)
		if err != nil {
			return nil, err
		}
		s.files[version] = signedRelease(version, lowest, b, pub, priv)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s.url = "http://" + l.Addr().String()
	s.srv = &http.Server{Handler: s}
	go func() { _ = s.srv.Serve(l) }()
	return s, nil
}

func (s *releaseSite) close() { _ = s.srv.Close() }

// signedRelease are the files of a release that has the one executable.
func signedRelease(version, lowest string, exe []byte, pub ed25519.PublicKey, priv ed25519.PrivateKey) map[string][]byte {
	name := strings.Join([]string{"nestbox", version, runtime.GOOS, runtime.GOARCH}, "_")
	info, _ := json.MarshalIndent(map[string]any{"schema": 1, "version": version, "minimum_compatible": lowest, "converts_from": lowest,
		"reads": siteReads, "files": map[string]string{runtime.GOOS + "-" + runtime.GOARCH: name}}, "", "  ")
	files := map[string][]byte{name: exe, "release.json": info}
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
	sums := fmt.Sprintf("%s  %s\n%s  release.json\n", sum(exe), name, sum(info))
	signed := ed25519.Sign(priv, []byte("nestbox release signature 1\nversion "+version+"\n"+sums))
	files["SHA256SUMS"] = []byte(sums)
	files["SHA256SUMS.sig"] = []byte("ed25519 " + sum(pub)[:16] + " " + base64.StdEncoding.EncodeToString(signed) + "\n")
	return files
}

func (s *releaseSite) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	if q.URL.Path == "/repos/"+siteRepo+"/releases" {
		list := []map[string]any{}
		for i, version := range sortedNames(s.files) {
			var assets []map[string]any
			for _, name := range sortedNames(s.files[version]) {
				assets = append(assets, map[string]any{"name": name, "size": len(s.files[version][name])})
			}
			list = append(list, map[string]any{"id": i + 1, "tag_name": "v" + version, "prerelease": false, "assets": assets})
		}
		_ = json.NewEncoder(w).Encode(list)
		return
	}
	rest, _ := strings.CutPrefix(q.URL.Path, "/"+siteRepo+"/releases/download/v")
	version, name, _ := strings.Cut(rest, "/")
	if b := s.files[version][name]; b != nil {
		_, _ = w.Write(b)
		return
	}
	http.NotFound(w, q)
}

// variables name the site to a build for tests.
func (s *releaseSite) variables() []string {
	return []string{"NESTBOX_TEST_RELEASE_SITE=" + s.url, "NESTBOX_TEST_RELEASE_REPO=" + siteRepo, "NESTBOX_TEST_RELEASE_KEY=" + s.key}
}

// withVariables adds variables to a definition of the system service, of the form that
// install writes.
func withVariables(definition string, vars []string) (string, error) {
	at, add := "\t<key>EnvironmentVariables</key>\n\t<dict>\n", func(name, value string) string {
		escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
		return "\t\t<key>" + escape(name) + "</key>\n\t\t<string>" + escape(value) + "</string>\n"
	}
	if strings.Contains(definition, "[Service]\n") { // a unit of systemd
		at, add = "[Service]\n", func(name, value string) string {
			return "Environment=" + strings.ReplaceAll(fmt.Sprintf("%q", name+"="+value), "%", "%%") + "\n"
		}
	}
	if strings.Count(definition, at) != 1 {
		return "", errors.New("the definition file has no variables of the form install writes")
	}
	more := ""
	for _, v := range vars {
		name, value, _ := strings.Cut(v, "=")
		more += add(name, value)
	}
	return strings.Replace(definition, at, at+more, 1), nil
}
