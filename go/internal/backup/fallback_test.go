package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAFolderRestoreTakesAnOlderIntactCopyOfAFileWhoseNewestCopyIsMissingAndRestoresTheRest(t *testing.T) {
	l := testLayout(t)
	d := mkdest(t, l)
	dir := filepath.Join(l.ConfigDir, "projects", "p")
	a, b, c := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl"), filepath.Join(dir, "c.jsonl")
	put(t, a, "a1\n")
	put(t, b, "b1\n")
	files := []file{{Rel: relName(l, a), Path: a}, {Rel: relName(l, b), Path: b}}
	r1, err := makeRun(context.Background(), opts(d, t0), files)
	if err != nil {
		t.Fatal(err)
	}
	put(t, a, "a2 longer\n")
	put(t, c, "c1\n")
	files = append(files, file{Rel: relName(l, c), Path: c})
	r2, err := makeRun(context.Background(), opts(d, t0.Add(time.Hour)), files)
	if err != nil {
		t.Fatal(err)
	}
	must(t, os.Remove(copyPathOf(d, r2.Dir, relName(l, a))))
	must(t, os.Remove(copyPathOf(d, r2.Dir, relName(l, c))))
	sel := selection{Projects: func(name string) bool { return name == "p" }}
	p, err := makePlan(l, d, []string{"box"}, sel, "")
	if err != nil {
		t.Fatalf("plan refused: %v", err)
	}
	got := map[string]string{}
	for _, it := range p.Items {
		got[it.Path] = it.Run
	}
	if len(p.Items) != 2 || got[a] != r1.Dir || got[b] != r1.Dir {
		t.Fatalf("items %+v", p.Items)
	}
	if len(p.Missing) != 1 || p.Missing[0] != c {
		t.Fatalf("files with no intact copy: %v", p.Missing)
	}
}

func TestAnEmptyDestinationThatHeldThisHostsRunsIsUnusable(t *testing.T) {
	l := testLayout(t)
	d := mkdest(t, l)
	o := opts(d, t0)
	o.HadRuns = true
	if _, err := makeRun(context.Background(), o, nil); err == nil {
		t.Fatal("an empty mount point was taken as the destination")
	}
	if ents, _ := os.ReadDir(d); len(ents) != 0 {
		t.Fatalf("written into it: %v", ents)
	}
	o.HadRuns = false
	if _, err := makeRun(context.Background(), o, nil); err != nil {
		t.Fatalf("a new destination: %v", err)
	}
	o.HadRuns, o.Now = true, t0.Add(time.Hour)
	if _, err := makeRun(context.Background(), o, nil); err != nil {
		t.Fatalf("a destination holding the host's runs: %v", err)
	}
}

func TestRetentionLeavesTheKeptRunsFoldersUnwalked(t *testing.T) {
	l := testLayout(t)
	d := mkdest(t, l)
	a := filepath.Join(l.ConfigDir, "projects", "p", "a.jsonl")
	put(t, a, "a\n")
	r, err := makeRun(context.Background(), opts(d, t0), []file{{Rel: relName(l, a), Path: a}})
	if err != nil {
		t.Fatal(err)
	}
	stray := copyPathOf(d, r.Dir, "stray")
	put(t, stray, "x")
	retain(opts(d, t0.Add(time.Hour)))
	if _, err := os.Stat(stray); err != nil {
		t.Fatal("a kept run's folder was walked")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
