package fakeclaude

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// samplesText holds what Claude Code writes, one sample a block; its head says
// how it is written.
//
//go:embed samples.txt
var samplesText string

// Sample is one text of Claude Code.
type Sample struct {
	Name    string // a pattern of claudetext, or a name of its own
	Variant string // which of the name's texts, "" when it has one
	Version string // the version of Claude Code it is of
	Date    string // when it was seen
	From    string // "run", "program" or "page"
	Text    string // without its last newline; {{name}} where a value stands
}

// key names a sample among all.
func (s Sample) key() string {
	if s.Variant == "" {
		return s.Name
	}
	return s.Name + "/" + s.Variant
}

var (
	blockHead   = regexp.MustCompile(`^== ([a-z0-9_]+)(?:/([a-z0-9_]+))? (\d+\.\d+\.\d+) (\d{4}-\d{2}-\d{2}) (run|program|page)$`)
	placeholder = regexp.MustCompile(`\{\{([a-z_]+)\}\}`)
)

// parseSamples reads the blocks of a text of samples. Before the first block
// stand only comments and blank lines.
func parseSamples(text string) ([]Sample, error) {
	var out []Sample
	var lines []string
	seen := map[string]bool{}
	end := func() error {
		if len(out) == 0 {
			return nil
		}
		s := &out[len(out)-1]
		s.Text = strings.TrimRight(strings.Join(lines, "\n"), "\n")
		lines = nil
		if s.Text == "" {
			return fmt.Errorf("%s: no text", s.key())
		}
		if strings.Contains(placeholder.ReplaceAllString(s.Text, ""), "{{") {
			return fmt.Errorf("%s: a {{ that begins no placeholder", s.key())
		}
		return nil
	}
	for n, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "== ") {
			switch {
			case len(out) > 0:
				lines = append(lines, line)
			case line != "" && !strings.HasPrefix(line, "#"):
				return nil, fmt.Errorf("line %d: text before the first block", n+1)
			}
			continue
		}
		if err := end(); err != nil {
			return nil, err
		}
		m := blockHead.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("line %d: %q heads no block", n+1, line)
		}
		s := Sample{Name: m[1], Variant: m[2], Version: m[3], Date: m[4], From: m[5]}
		if _, err := time.Parse(time.DateOnly, s.Date); err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		if seen[s.key()] {
			return nil, fmt.Errorf("line %d: %s stands twice", n+1, s.key())
		}
		seen[s.key()] = true
		out = append(out, s)
	}
	if err := end(); err != nil {
		return nil, err
	}
	return out, nil
}

var samples = sync.OnceValue(func() []Sample {
	s, err := parseSamples(samplesText)
	if err != nil {
		panic("fakeclaude: samples.txt: " + err.Error())
	}
	return s
})

// Samples are the texts of Claude Code that the stand-in answers with.
func Samples() []Sample { return slices.Clone(samples()) }

// fill is the sample of that name ("name" or "name/variant") with its
// placeholders filled: with is each placeholder's name and value in turn. It
// panics on a name no sample has, on a placeholder without a value and on a
// value without a placeholder.
func fill(key string, with ...string) string {
	all := samples()
	i := slices.IndexFunc(all, func(s Sample) bool { return s.key() == key })
	if i < 0 || len(with)%2 != 0 {
		panic(fmt.Sprintf("fakeclaude: no sample %q, or a value without its name: %q", key, with))
	}
	values := map[string]string{}
	for j := 0; j < len(with); j += 2 {
		values[with[j]] = with[j+1]
	}
	used := map[string]bool{}
	text := placeholder.ReplaceAllStringFunc(all[i].Text, func(p string) string {
		name := p[2 : len(p)-2]
		v, ok := values[name]
		if !ok {
			panic(fmt.Sprintf("fakeclaude: sample %s: no value for %s", key, p))
		}
		used[name] = true
		return v
	})
	if len(used) != len(values) {
		panic(fmt.Sprintf("fakeclaude: sample %s has not all of the placeholders %q", key, with))
	}
	return text
}

// inString is s as it stands inside a string of JSON.
func inString(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}
