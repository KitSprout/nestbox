package main

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"text/tabwriter"
)

// A case counts as slower only past all three: a tenth of the old version's
// median, a millisecond (below which nobody notices), and the difference
// between the two hosts of the same version.
const (
	slowerShare = 0.10
	slowerMS    = 1.0
)

type verdict string

const (
	noChange verdict = ""
	slower   verdict = "slower"
	faster   verdict = "faster"
	newCase  verdict = "new" // the old version does not have it
)

// sides are one case's times in milliseconds: the old version's, the new
// one's, and those of a second host of the new one.
type sides struct{ Old, New, Same []float64 }

type times struct {
	// High is the time 95 of 100 runs stay under.
	Median float64 `json:"p50_ms"`
	High   float64 `json:"p95_ms"`
	N      int     `json:"runs"`
}

type caseResult struct {
	Name string `json:"name"`
	Old  *times `json:"old,omitempty"`
	New  times  `json:"new"`
	// Same is the second host of the new version; what it differs from New
	// is the noise of the measurement.
	Same times `json:"same"`
	// ChangeMS and ChangePct are New's median less Old's.
	ChangeMS  *float64 `json:"change_ms,omitempty"`
	ChangePct *float64 `json:"change_pct,omitempty"`
	NoiseMS   float64  `json:"noise_ms"`
	Verdict   verdict  `json:"verdict,omitempty"`
}

// build is one side's program.
type build struct {
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
	Bytes  int64  `json:"bytes"`
}

// result is a whole run, as the JSON file holds it.
type result struct {
	Schema     int          `json:"schema"`
	MeasuredAt string       `json:"measured_at"`
	OS         string       `json:"os"`
	Arch       string       `json:"arch"`
	CPUs       int          `json:"cpus"`
	Old        build        `json:"old"`
	New        build        `json:"new"`
	Cases      []caseResult `json:"cases"`
}

func judge(name string, s sides) caseResult {
	r := caseResult{Name: name, New: timesOf(s.New), Same: timesOf(s.Same)}
	r.NoiseMS = round(r.Same.Median - r.New.Median)
	if len(s.Old) == 0 {
		r.Verdict = newCase
		return r
	}
	old := timesOf(s.Old)
	ms := round(r.New.Median - old.Median)
	pct := round(100 * (r.New.Median - old.Median) / old.Median)
	r.Old, r.ChangeMS, r.ChangePct = &old, &ms, &pct
	// Judged on the medians as measured: a rounded one could reach a limit
	// the measured one stays under.
	was, is := percentile(s.Old, 50), percentile(s.New, 50)
	if d := math.Abs(is - was); d >= slowerMS && d >= slowerShare*was && d > math.Abs(percentile(s.Same, 50)-is) {
		r.Verdict = slower
		if is < was {
			r.Verdict = faster
		}
	}
	return r
}

func timesOf(v []float64) times {
	return times{Median: round(percentile(v, 50)), High: round(percentile(v, 95)), N: len(v)}
}

// percentile is the nearest-rank percentile p of v, which keeps its order.
func percentile(v []float64, p float64) float64 {
	s := slices.Sorted(slices.Values(v))
	return s[max(1, int(math.Ceil(p/100*float64(len(s)))))-1]
}

func round(f float64) float64 { return math.Round(f*1000) / 1000 }

// print writes the table: every case with every difference, not only those
// that count as slower.
func (r result) print(w io.Writer) {
	fmt.Fprintf(w, "%s (%s) against %s (%s), %s/%s; times in ms, start to end\n\n",
		r.New.Ref, r.New.Commit, r.Old.Ref, r.Old.Commit, r.OS, r.Arch)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintf(tw, "case\told p50\told p95\tnew p50\tnew p95\tchange\t\tsame version\t\t\n")
	var slow []string
	for _, c := range r.Cases {
		old50, old95, ms, pct := "-", "-", "-", "-"
		if c.Old != nil {
			old50, old95 = fmt.Sprintf("%.2f", c.Old.Median), fmt.Sprintf("%.2f", c.Old.High)
			ms, pct = fmt.Sprintf("%+.2f", *c.ChangeMS), fmt.Sprintf("%+.1f%%", *c.ChangePct)
		}
		mark := string(c.Verdict)
		switch c.Verdict {
		case newCase:
			mark = "not in " + r.Old.Ref
		case slower:
			slow = append(slow, c.Name)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%.2f\t%.2f\t%s\t%s\t%+.2f\t%s\t\n",
			c.Name, old50, old95, c.New.Median, c.New.High, ms, pct, c.NoiseMS, mark)
	}
	tw.Flush()
	fmt.Fprintf(w, "\nexecutable: %s -> %s\n", megabytes(r.Old.Bytes), megabytes(r.New.Bytes))
	if len(slow) == 0 {
		fmt.Fprintf(w, "Nothing is slower than %s by %.0f%%, %.0f ms and more than the same version differs from itself.\n",
			r.Old.Ref, 100*slowerShare, slowerMS)
		return
	}
	fmt.Fprintf(w, "%d of %d slower than %s: %s\n", len(slow), len(r.Cases), r.Old.Ref, strings.Join(slow, ", "))
}

func megabytes(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }
