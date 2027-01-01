package api

import "testing"

// Each outcome has one text, whoever shows it.
func TestEachOutcomeHasOneText(t *testing.T) {
	t.Parallel()
	for want, s := range map[string]Standing{
		"up to date":        {Outcome: OutcomeUpToDate},
		"new version 1.1.0": {Outcome: OutcomeNewVersion, Version: "1.1.0"},
		"switching to 1.1.0: starting its background process":   {Outcome: OutcomeSwitching, Version: "1.1.0", Stage: "warden"},
		"switching to 1.1.0: restarting nestbox on it, waiting": {Outcome: OutcomeSwitching, Version: "1.1.0", Stage: "keeper", Detail: "waiting"},
		"switching to 1.1.0":                           {Outcome: OutcomeSwitching, Version: "1.1.0"},
		"1.1.0 needs 'nestbox update'":                 {Outcome: OutcomeWaiting, Version: "1.1.0", Reason: ReasonConversion},
		"1.1.0 needs nestbox 1.0.5 first":              {Outcome: OutcomeWaiting, Version: "1.1.0", Reason: ReasonConversion, Detail: "nestbox 1.0.5 first"},
		"1.1.0 waits: feeds 1.4.0 does not run on it":  {Outcome: OutcomeWaiting, Version: "1.1.0", Reason: ReasonExtension, Detail: "feeds 1.4.0 does not run on it"},
		"1.1.0 needs Claude Code 2.1.400 or newer":     {Outcome: OutcomeWaiting, Version: "1.1.0", Reason: ReasonClaudeMinimum, Detail: "Claude Code 2.1.400 or newer"},
		"1.1.0 waits: an extension does not run on it": {Outcome: OutcomeWaiting, Version: "1.1.0", Reason: ReasonExtension},
		"2.1.350 refused: below the minimum version in Claude Code's settings": {Outcome: OutcomeRefused, Version: "2.1.350",
			Reason: ReasonBelowMinimum},
		"1.1.0 refused":                              {Outcome: OutcomeRefused, Version: "1.1.0"}, // as 0.4.1 kept it, without its reason
		"1.1.0 refused: some new code":               {Outcome: OutcomeRefused, Version: "1.1.0", Reason: "some_new_code"},
		"1.1.0 did not run here":                     {Outcome: OutcomeBad, Version: "1.1.0", Reason: "not_online"},
		"2.1.351 held: its status cannot be read":    {Outcome: OutcomeHeld, Version: "2.1.351", Reason: "limited"},
		"2.1.351 held: it lacks --gone":              {Outcome: OutcomeHeld, Version: "2.1.351", Reason: "capability", Detail: "it lacks --gone"},
		"last check failed":                          {Outcome: OutcomeCheckFailed, Reason: ReasonFetchFailed},
		"last check failed: the disk is full":        {Outcome: OutcomeCheckFailed, Reason: ReasonNoSpace},
		"not checked":                                {Outcome: OutcomeNotChecked},
		"not checked: this build has no release key": {Outcome: OutcomeNotChecked, Reason: ReasonNoKey},
	} {
		if got := s.Text(); got != want {
			t.Errorf("%+v: %q, want %q", s, got, want)
		}
	}
	if got := (Standing{Outcome: "a later word"}).Text(); got != "not checked" {
		t.Errorf("a word that is not known: %q", got)
	}
}

func TestEachStageOfASwitchHasItsWords(t *testing.T) {
	t.Parallel()
	for code, want := range map[string]string{"warden": "while starting its background process", "check": "at the check of this host",
		"canary": "while trying it in one folder", "a_later_one": "at a later one", "": "before its first step"} {
		if got := StageFailed(code); got != want {
			t.Errorf("%q: failed %q, want %q", code, got, want)
		}
	}
	for code, want := range map[string]string{"canary": "trying it in one folder first", "a_later_one": "a later one"} {
		if got := StageDoing(code); got != want {
			t.Errorf("%q: %q, want %q", code, got, want)
		}
	}
}

func TestAVersionIsNewerByItsNumbers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.5.0", "0.4.1", true}, {"0.4.1", "0.5.0", false}, {"0.10.0", "0.9.9", true}, {"2.1.353", "2.1.352", true}, {"1.0.0", "1.0.0", false}, {"0.5.1-dev", "0.5.0", true}} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("%s above %s: %v", c.a, c.b, got)
		}
	}
}
