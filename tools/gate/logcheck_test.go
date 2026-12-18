package main

import (
	"strings"
	"testing"
)

func loggingProblems(t *testing.T, files map[string]string) ([]string, string) {
	t.Helper()
	e := fixture(t, withStubs(files))
	tm, err := loadTyped(e)
	if err != nil {
		t.Fatal(err)
	}
	return checkLogging(e, tm)
}

const cleanLogging = `package online

import (
	"errors"
	"log/slog"

	"nestbox/internal/logx"
)

const codeDown = "folder_down"

func work(l *logx.Logger, op string) error {
	l.Info("restart", "The server was restarted.", slog.String("folder", "web"))
	l.Warn("online.judge", codeDown, "The folder is down.")
	l.WarnErr("online.probe", errors.New("x"), "The probe failed.")
	l.Info(op, "A request was answered.")
	_ = logx.Record{Level: logx.Warn, Op: "x", Msg: "A warning.", Code: "a_code"}
	_ = logx.Record{Level: logx.Info, Op: "x", Msg: "A note."}
	return logx.Code(errors.New("y"), "probe_failed")
}
`

func TestLoggingOfACleanModulePasses(t *testing.T) {
	problems, counts := loggingProblems(t, map[string]string{"go/internal/online/online.go": cleanLogging})
	if len(problems) > 0 {
		t.Errorf("problems on a clean module:\n  %s", strings.Join(problems, "\n  "))
	}
	if !strings.Contains(counts, "5 log calls read; 1 pass their operation or reason code as a variable; 0 go through") {
		t.Errorf("counts: %s", counts)
	}
}

func TestLoggingStepFindsPlantedViolations(t *testing.T) {
	problems, counts := loggingProblems(t, map[string]string{
		"go/internal/online/online.go": cleanLogging,
		"go/internal/folders/folders.go": `package folders

import (
	"errors"
	"log"
	"log/slog"

	"nestbox/internal/logx"
)

func work(l *logx.Logger) error {
	l.Info("", "No operation.")
	l.Info("Restart Now", "A bad operation.")
	l.Info("restart", "")
	l.Warn("restart", "", "No code.")
	l.Warn("restart", "Bad Code", "A bad code.")
	slog.Info("Around logx.")
	log.Println("Around logx.")
	_ = logx.Record{Level: logx.Error, Op: "x", Msg: "m"}
	_ = logx.Record{Level: logx.Warn, Op: "x", Msg: "m", Code: ""}
	return logx.Code(errors.New("y"), "")
}

func records() {
	_ = logx.Record{Level: logx.Info, Op: "", Msg: ""}
	_ = logx.Record{Level: logx.Info, Msg: "No operation."}
	_ = logx.Record{Level: logx.Info, Op: "Bad Op", Msg: "A bad operation."}
	_ = logx.Record{Level: logx.Info, Op: "x"}
}

type lg interface{ Info(op, msg string, args ...any) }

func hidden(l *logx.Logger) {
	var i lg = l
	i.Info("Bad Op", "")
	w := l.Warn
	w("Bad Op", "", "")
}
`,
		"go/internal/folders/folders_test.go": `package folders

import (
	"log"
	"testing"
)

func TestX(t *testing.T) { log.Println("tests may") }
`,
	})
	for _, want := range [][]string{
		{"folders.go:12:", "the operation of a log call is empty"},
		{"folders.go:13:", `the operation of a log call "Restart Now" is not a lowercase name`},
		{"folders.go:14:", "a log call with an empty message"},
		{"folders.go:15:", "the reason code of a warn record is empty"},
		{"folders.go:16:", `the reason code of a warn record "Bad Code" is not a lowercase name`},
		{"folders.go:17:", "slog.Info writes or makes a logger outside logx"},
		{"folders.go:5:", "the standard log package is imported"},
		{"folders.go:19:", "a log record at level Error without a reason code"},
		{"folders.go:20:", "a log record at level Warn without a reason code"},
		{"folders.go:21:", "the reason code given to logx.Code is empty"},
		{"folders.go:25:", "a log record without an operation"},
		{"folders.go:25:", "a log record with an empty message"},
		{"folders.go:26:", "a log record without an operation"},
		{"folders.go:27:", `the operation of a log record "Bad Op" is not a lowercase name`},
		{"folders.go:28:", "a log record without a message"},
	} {
		wantProblem(t, problems, want...)
	}
	if len(problems) != 15 {
		t.Errorf("got %d problems, want 15:\n  %s", len(problems), strings.Join(problems, "\n  "))
	}
	// The calls through an interface and a method value cannot be checked;
	// they are counted in the note.
	if !strings.Contains(counts, "2 go through an interface or a method value") {
		t.Errorf("counts: %s", counts)
	}
}

func TestLoggingStepReportsThroughTheGate(t *testing.T) {
	e := fixture(t, withStubs(map[string]string{"go/internal/online/online.go": strings.Replace(cleanLogging,
		`"restart", "The server`, `"", "The server`, 1)}))
	var r report
	stepLogging(e, &r)
	wantFailure(t, &r, "online.go:13:", "the operation of a log call is empty")
	if len(r.failures) != 1 {
		t.Errorf("failures: %q", r.failures)
	}
}
