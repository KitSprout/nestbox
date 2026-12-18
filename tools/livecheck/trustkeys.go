package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Claude Code's global file keeps one member of "projects" per folder path.
// The run removes the members of its own folders that were absent before it
// started, by splicing bytes: every other byte of the file stays as it was.
// The file is replaced the way the program writes it: a new file beside it,
// renamed over it only if the file did not change since it was read, and
// read back after.

// jnode is a parsed JSON value with its byte span [start, end).
type jnode struct {
	kind    byte // '{', '[', '"', or 'v'
	start   int
	end     int
	members []jmember
}

type jmember struct {
	key      string
	keyStart int
	val      *jnode
}

type jparser struct {
	b   []byte
	pos int
}

// parseJSON reads a text already known to be valid JSON.
func parseJSON(b []byte) *jnode {
	p := jparser{b: b}
	p.ws()
	return p.value()
}

func (p *jparser) ws() {
	for p.pos < len(p.b) && strings.IndexByte(" \t\n\r", p.b[p.pos]) >= 0 {
		p.pos++
	}
}

func (p *jparser) value() *jnode {
	n := &jnode{start: p.pos}
	switch p.b[p.pos] {
	case '{':
		n.kind = '{'
		p.pos++
		p.ws()
		for p.b[p.pos] != '}' {
			ks := p.pos
			p.str()
			m := jmember{keyStart: ks}
			_ = json.Unmarshal(p.b[ks:p.pos], &m.key)
			p.ws()
			p.pos++ // ':'
			p.ws()
			m.val = p.value()
			n.members = append(n.members, m)
			p.ws()
			if p.b[p.pos] == ',' {
				p.pos++
				p.ws()
			}
		}
		p.pos++
	case '[':
		n.kind = '['
		p.pos++
		p.ws()
		for p.b[p.pos] != ']' {
			p.value()
			p.ws()
			if p.b[p.pos] == ',' {
				p.pos++
				p.ws()
			}
		}
		p.pos++
	case '"':
		n.kind = '"'
		p.str()
	default:
		n.kind = 'v'
		for p.pos < len(p.b) && strings.IndexByte(",]} \t\n\r", p.b[p.pos]) < 0 {
			p.pos++
		}
	}
	n.end = p.pos
	return n
}

func (p *jparser) str() {
	p.pos++
	for p.b[p.pos] != '"' {
		if p.b[p.pos] == '\\' {
			p.pos++
		}
		p.pos++
	}
	p.pos++
}

// member returns the value of the last member named key, or nil.
func (n *jnode) member(key string) *jnode {
	if n == nil || n.kind != '{' {
		return nil
	}
	for i := len(n.members) - 1; i >= 0; i-- {
		if n.members[i].key == key {
			return n.members[i].val
		}
	}
	return nil
}

// removeMember deletes member i of object n with its separator.
func removeMember(b []byte, n *jnode, i int) []byte {
	splice := func(start, end int) []byte {
		out := make([]byte, 0, len(b)-(end-start))
		out = append(out, b[:start]...)
		return append(out, b[end:]...)
	}
	ms := n.members
	switch {
	case len(ms) == 1:
		return splice(n.start+1, n.end-1)
	case i < len(ms)-1:
		return splice(ms[i].keyStart, ms[i+1].keyStart)
	default:
		return splice(ms[i-1].val.end, ms[i].val.end)
	}
}

// removeProjects returns the text with every member of "projects" whose key
// is in keys removed, and the keys it removed. Text that is not JSON is
// refused.
func removeProjects(b []byte, keys []string) ([]byte, []string, error) {
	if !json.Valid(b) {
		return nil, nil, errors.New("the file is not JSON")
	}
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	var removed []string
	for {
		root := parseJSON(b)
		projects := root.member("projects")
		if projects == nil || projects.kind != '{' {
			return b, removed, nil
		}
		found := -1
		for i, m := range projects.members {
			if want[m.key] {
				found = i
				break
			}
		}
		if found < 0 {
			return b, removed, nil
		}
		removed = append(removed, projects.members[found].key)
		b = removeMember(b, projects, found)
	}
}

// globalState is what the run reads of Claude Code's global file: the keys
// under "projects", the Remote Control consent and each folder's trust, as
// raw JSON ("" when absent).
type globalState struct {
	Exists   bool
	Projects []string
	Consent  string
	Trust    map[string]string
}

// readGlobal reads Claude Code's global file.
func readGlobal(path string) (globalState, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return globalState{Trust: map[string]string{}}, nil
	}
	if err != nil {
		return globalState{}, err
	}
	return parseGlobal(b)
}

func parseGlobal(b []byte) (globalState, error) {
	g := globalState{Exists: true, Trust: map[string]string{}}
	var doc struct {
		Consent  json.RawMessage                       `json:"remoteDialogSeen"`
		Projects map[string]map[string]json.RawMessage `json:"projects"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return globalState{}, fmt.Errorf("the file is not JSON of the form Claude Code writes: %w", err)
	}
	g.Consent = string(doc.Consent)
	for k, v := range doc.Projects {
		g.Projects = append(g.Projects, k)
		g.Trust[k] = string(v["hasTrustDialogAccepted"])
	}
	sort.Strings(g.Projects)
	return g, nil
}

// replaceRetries is how often a replace is tried when another writer
// changed the file meanwhile.
const replaceRetries = 5

// removeTrustKeys removes the members of "projects" named in keys from the
// file at path, the way the program writes a shared file. It returns the
// keys it removed.
func removeTrustKeys(path string, keys []string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	target := path
	if r, err := filepath.EvalSymlinks(path); err == nil {
		target = r
	}
	for attempt := 0; ; attempt++ {
		old, err := os.ReadFile(target)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		next, removed, err := removeProjects(old, keys)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if len(removed) == 0 {
			return nil, nil
		}
		if !json.Valid(next) {
			return nil, fmt.Errorf("%s: the edited text is not JSON; nothing was written", path)
		}
		done, err := replaceIfUnchanged(target, old, next)
		if err != nil {
			return nil, err
		}
		if done {
			return removed, nil
		}
		if attempt >= replaceRetries {
			return nil, fmt.Errorf("%s kept changing while it was written; nothing was removed", path)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// replaceIfUnchanged writes next beside target and renames it over target
// when target still holds old; done is false when it did not (or the read
// back differs), so the caller reads again.
func replaceIfUnchanged(target string, old, next []byte) (bool, error) {
	fi, err := os.Stat(target)
	if err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".livecheck-*")
	if err != nil {
		return false, err
	}
	name := tmp.Name()
	_, werr := tmp.Write(next)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, fi.Mode().Perm())
	}
	if werr != nil {
		_ = os.Remove(name)
		return false, werr
	}
	cur, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(cur, old) {
		_ = os.Remove(name)
		return false, err
	}
	if err := os.Rename(name, target); err != nil {
		_ = os.Remove(name)
		return false, err
	}
	if d, err := os.Open(filepath.Dir(target)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	back, err := os.ReadFile(target)
	if err != nil {
		return false, err
	}
	return bytes.Equal(back, next), nil
}
