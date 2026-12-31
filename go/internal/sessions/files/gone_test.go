package files

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	logNoSession = "[ERROR] CCRClient: 3 consecutive 404s — session gone, exiting"
	logDelivery  = "[WARN] CCRClient: delivery batch returned 404"
	logBeat      = "[DEBUG] CCRClient: Heartbeat sent"
	logOrdinary  = "[DEBUG] an ordinary message"
)

func TestASessionIsGoneWhereTheLastWordOfItsLogSaysSo(t *testing.T) {
	began := time.Date(2026, 12, 31, 13, 0, 0, 0, time.UTC)
	at := func(s int, line string) string {
		return began.Add(time.Duration(s)*time.Second).Format("2006-01-02T15:04:05.000Z") + " " + line + "\n"
	}
	ends := at(100, logBeat) + at(118, logDelivery) + at(119, logDelivery) + at(120, logNoSession)
	for _, c := range []struct {
		name       string
		log, older string
		gone       int // seconds after the process began; 0 for not
	}{
		{"no log", "", "", 0},
		{"no such line", at(1, logBeat), "", 0},
		{"the line ends the log", ends, "", 120},
		{"lines of the same end follow", ends + at(121, logOrdinary) + "  at x\n", "", 120},
		{"the line twice", ends + at(121, logNoSession), "", 121},
		{"of the process before", at(-20, logNoSession) + at(1, logOrdinary), "", 0},
		{"of the process before, and nothing since", at(-20, logNoSession), "", 0},
		{"connected again since", ends + at(125, "[DEBUG] SSETransport: Connected"), "", 0},
		{"a heartbeat of the same process, as it ends", ends + at(121, logBeat), "", 120},
		{"a heartbeat since", ends + at(135, logBeat), "", 0},
		{"another process wrote since", ends + at(400, logOrdinary), "", 0},
		{"a login that failed", at(1, "[ERROR] CCRClient: 3 consecutive auth failures with a valid-looking token — server-side auth unrecoverable, exiting"), "", 0},
		{"the 404s alone", at(1, logDelivery) + at(2, logDelivery), "", 0},
		{"quoted in a line", at(1, "[ERROR] Hook output: CCRClient: 3 consecutive 404s — session gone, exiting"), "", 0},
		{"quoted without a stamp", at(1, "[DEBUG] a tool said:") + "[ERROR] CCRClient: 3 consecutive 404s — session gone, exiting\n", "", 0},
		{"another log quoted with its stamps", at(300, "[DEBUG] a tool said:") + at(120, logNoSession), "", 0},
		{"of another level", at(1, "[DEBUG] CCRClient: 3 consecutive 404s — session gone, exiting"), "", 0},
		{"cut off in the line", strings.TrimSuffix(ends, " exiting\n"), "", 0},
		{"the clock was set back after it", ends + at(60, logOrdinary), "", 0},
		{"at the older place", "", ends, 120},
		{"at the older place, and the session went on at the new one", at(130, logOrdinary) + at(300, logOrdinary), ends, 0},
		{"at the new place, after the older one", ends, at(50, logBeat), 120},
	} {
		dir := t.TempDir()
		logs := []string{filepath.Join(dir, "new.log"), filepath.Join(dir, "older.log")}
		for i, text := range []string{c.log, c.older} {
			if text == "" {
				continue
			}
			if err := os.WriteFile(logs[i], []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		want := time.Time{}
		if c.gone > 0 {
			want = began.Add(time.Duration(c.gone) * time.Second)
		}
		if got := GoneAt(logs, began); !got.Equal(want) {
			t.Errorf("%s: gone at %v, want %v", c.name, got, want)
		}
	}
}

// Of a long log only the end is read, in which the line stands.
func TestTheEndOfALongLogTellsThatASessionIsGone(t *testing.T) {
	began := time.Date(2026, 12, 31, 13, 0, 0, 0, time.UTC)
	stamp := began.Add(time.Minute).Format("2006-01-02T15:04:05.000Z")
	log := write(t, strings.Repeat(stamp+" "+logOrdinary+"\n", tailBytes/40)+stamp+" "+logNoSession+"\n")
	if got := GoneAt([]string{log}, began); !got.Equal(began.Add(time.Minute)) {
		t.Errorf("gone at %v", got)
	}
}
