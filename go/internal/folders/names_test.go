package folders

import "testing"

func TestAShortNameIsTheFolderNameInLowercaseLettersDigitsAndHyphens(t *testing.T) {
	cases := map[string]string{
		"web":                                   "web",
		"My Project_2":                          "my-project-2",
		"--Odd..Name--":                         "odd-name",
		"!!!":                                   "folder",
		"":                                      "folder",
		"averyveryverylongfoldernamethatgoeson": "averyveryverylongfoldern",
	}
	for in, want := range cases {
		got := shortFrom(in, func(string) bool { return false })
		if got != want {
			t.Errorf("shortFrom(%q) = %q, want %q", in, got, want)
		}
		if len(got) > shortNameMax {
			t.Errorf("shortFrom(%q) = %q is longer than %d", in, got, shortNameMax)
		}
	}
}

func TestATakenShortNameGetsTheNextNumber(t *testing.T) {
	taken := map[string]bool{"web": true, "web-2": true}
	if got := shortFrom("web", func(s string) bool { return taken[s] }); got != "web-3" {
		t.Fatalf("got %q", got)
	}
}

func TestANumberSuffixIsFittedByCuttingTheName(t *testing.T) {
	long := "abcdefghijklmnopqrstuvwx" // exactly the maximum
	taken := map[string]bool{long: true}
	got := shortFrom(long, func(s string) bool { return taken[s] })
	if got != "abcdefghijklmnopqrstuv-2" || len(got) != shortNameMax {
		t.Fatalf("got %q (%d)", got, len(got))
	}
}

func TestEntryIsReservedAsAShortName(t *testing.T) {
	if got := shortFrom("entry", reservedOnly); got != "entry-2" {
		t.Fatalf("got %q", got)
	}
	if err := checkShort("entry", reservedOnly); err == nil {
		t.Fatal("entry was accepted")
	}
}

func reservedOnly(s string) bool { return s == "entry" }

func TestAnUnusableShortNameIsRefusedWithTheFirstUsableSuggestion(t *testing.T) {
	taken := func(s string) bool { return s == "web" || s == "entry" }
	cases := []struct{ in, suggest string }{
		{"Web Site", "web-site"},
		{"web", "web-2"},
		{"entry", "entry-2"},
		{"xabcdefghijklmnopqrstuvwxyz", "xabcdefghijklmnopqrstuvw"},
	}
	for _, c := range cases {
		err := checkShort(c.in, taken)
		if err == nil {
			t.Errorf("%q was accepted", c.in)
			continue
		}
		if got := suggestShort(c.in, taken); got != c.suggest {
			t.Errorf("suggestion for %q = %q, want %q", c.in, got, c.suggest)
		}
	}
	if err := checkShort("docs", taken); err != nil {
		t.Errorf("docs refused: %v", err)
	}
}

func TestHostNamesAreLowercaseLettersDigitsAndHyphensUpTo32(t *testing.T) {
	good := []string{"box", "box-2", "a"}
	bad := []string{"", "Box", "has space", "under_score", "abcdefghijklmnopqrstuvwxyz0123456", "-x"}
	for _, s := range good {
		if err := validHostName(s); err != nil {
			t.Errorf("%q refused: %v", s, err)
		}
	}
	for _, s := range bad {
		if validHostName(s) == nil {
			t.Errorf("%q accepted", s)
		}
	}
	if got := HostNameFrom("Studio-Mini.local"); got != "studio-mini" {
		t.Errorf("hostname became %q", got)
	}
	if got := HostNameFrom(""); got != "host" {
		t.Errorf("empty hostname became %q", got)
	}
}

func TestAllIsRefusedAsAShortNameBecauseRestartTakesItForEveryFolder(t *testing.T) {
	if err := checkShort("all", func(string) bool { return false }); err == nil {
		t.Fatal("all was accepted")
	}
}
