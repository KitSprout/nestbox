package settings_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

type expiry struct {
	At     string `toml:"at"`
	Action string `toml:"action"`
}

type dispatchRule struct {
	From  string `toml:"from"`
	Label string `toml:"label"`
	To    string `toml:"to"`
}

const usageIntervalFloor = 5 * time.Minute

// A sample of the keys the modules declare, one of each form.
var (
	updateClaude = settings.String("update.claude", "auto", decl.Host,
		settings.Confirm(decl.AtOnce), settings.OneOf("auto", "off"), settings.Doc("Claude Code update mode."))
	checkInterval = settings.Duration("update.check_interval", "24h", decl.Host, settings.Confirm(decl.AtOnce))
	usageInterval = settings.Duration("usage.interval", "10m", decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(usageIntervalFloor))
	restartAfter  = settings.Duration("online.restart_after", "180s", decl.Host, settings.Confirm(decl.AtOnce))
	logRetention  = settings.DurationOrOff("limits.log_retention", "720h", decl.Host, settings.Confirm(decl.AtOnce))
	ratePerMinute = settings.IntOrOff("messaging.rate_per_minute", settings.On(60), decl.Host,
		settings.Confirm(decl.AtOnce), settings.Min(1))
	readsPerHour = settings.IntOrOff("usage.session_reads_per_hour", settings.Off[int](), decl.Host,
		settings.Confirm(decl.AtOnce))
	defaultsCapacity = settings.OptInt("defaults.capacity", decl.Host, settings.Effect(decl.AtRestart),
		settings.Min(1))
	entryCapacity  = settings.Inherit("entry.capacity", decl.Entry, defaultsCapacity, settings.Effect(decl.AtRestart))
	folderCapacity = settings.Inherit("folder.capacity", decl.Folder, defaultsCapacity, settings.Effect(decl.AtRestart))
	permissionMode = settings.OptString("folder.permission_mode", decl.Folder, settings.Effect(decl.AtRestart))
	folderShort    = settings.String("folder.short", "", decl.Folder, settings.Required())
	folderPath     = settings.String("folder.path", "", decl.Folder, settings.Required())
	folderState    = settings.String("folder.state", "enabled", decl.Folder,
		settings.Effect(decl.WhenIdle), settings.OneOf("enabled", "disabled"))
	extraFlags    = settings.Strings("folder.service.extra_flags", []string{}, decl.Folder, settings.Effect(decl.AtRestart))
	folderExpires = settings.OptTable[expiry]("folder.expires", decl.Folder, settings.DefaultText("absent"))
	remindDays    = settings.Ints("login.remind_days", []int{7, 3, 1}, decl.Host, settings.Confirm(decl.AtOnce))
	protectFiles  = settings.Bool("protect.files", true, decl.Host, settings.Effect(decl.AtNextStart))
	hostName      = settings.String("host_name", "", decl.Host, settings.Confirm(decl.AtOnce),
		settings.Effect(decl.AtNextStart)).DefaultFrom("hostname", func() string { return "box" })
	untargeted = settings.String("rules.default_handler.untargeted", "", decl.Rules)
	dispatch   = settings.Table[[]dispatchRule]("rules.dispatch", nil, decl.Rules, settings.DefaultText("none"))
	maxCost    = settings.Float("runs.max_cost_usd", 1, decl.Host, settings.Confirm(decl.AtOnce),
		settings.Reserved("nestbox has no one-shot runs; setting it is refused"))
	configDir = settings.String("folder.config_dir", "", decl.Folder, settings.Effect(decl.AtRestart),
		settings.DefaultText("reserved"), settings.Reserved("a config folder per service comes later"))
)

var sampleKeys = []decl.Key{
	updateClaude, checkInterval, usageInterval, restartAfter, logRetention, ratePerMinute, readsPerHour,
	defaultsCapacity, entryCapacity, folderCapacity, permissionMode, folderShort, folderPath, folderState,
	extraFlags, folderExpires, remindDays, protectFiles, hostName, untargeted, dispatch, maxCost, configDir,
}

func registry(t *testing.T) *settings.Registry {
	t.Helper()
	r, err := settings.NewRegistry(sampleKeys...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestKeysDescribeThemselvesAsTheReferenceWritesThem(t *testing.T) {
	cases := []struct {
		key     decl.Key
		def     string
		scope   decl.Scope
		confirm decl.Confirm
		effect  decl.Effect
		off     bool
	}{
		{updateClaude, `"auto"`, decl.Host, decl.AtOnce, decl.Now, false},
		{checkInterval, `"1d"`, decl.Host, decl.AtOnce, decl.Now, false},
		// The key declared as "180s", shown as every value of the key is.
		{restartAfter, `"3m"`, decl.Host, decl.AtOnce, decl.Now, false},
		{logRetention, `"30d"`, decl.Host, decl.AtOnce, decl.Now, true},
		{ratePerMinute, `60`, decl.Host, decl.AtOnce, decl.Now, true},
		{readsPerHour, `"off"`, decl.Host, decl.AtOnce, decl.Now, true},
		{defaultsCapacity, `unset`, decl.Host, decl.Confirmed, decl.AtRestart, false},
		{entryCapacity, `[defaults]`, decl.Entry, decl.Confirmed, decl.AtRestart, false},
		{folderCapacity, `[defaults]`, decl.Folder, decl.Confirmed, decl.AtRestart, false},
		{folderShort, `required`, decl.Folder, decl.Confirmed, decl.Now, false},
		{folderState, `"enabled"`, decl.Folder, decl.Confirmed, decl.WhenIdle, false},
		{extraFlags, `[]`, decl.Folder, decl.Confirmed, decl.AtRestart, false},
		{folderExpires, `absent`, decl.Folder, decl.Confirmed, decl.Now, false},
		{remindDays, `[7, 3, 1]`, decl.Host, decl.AtOnce, decl.Now, false},
		{protectFiles, `true`, decl.Host, decl.Confirmed, decl.AtNextStart, false},
		{hostName, `hostname`, decl.Host, decl.AtOnce, decl.AtNextStart, false},
		{untargeted, `""`, decl.Rules, decl.Confirmed, decl.Now, false},
		{dispatch, `none`, decl.Rules, decl.Confirmed, decl.Now, false},
		{maxCost, `1.0`, decl.Host, decl.AtOnce, decl.Now, false},
	}
	for _, c := range cases {
		k := c.key
		if k.Default() != c.def || k.Scope() != c.scope || k.Confirm() != c.confirm || k.Effect() != c.effect ||
			k.OffAllowed() != c.off {
			t.Errorf("%s: got default %s, scope %v, confirm %v, effect %v, off %v", k.Name(), k.Default(),
				k.Scope(), k.Confirm(), k.Effect(), k.OffAllowed())
		}
	}
	if updateClaude.Doc() != "Claude Code update mode." {
		t.Errorf("doc %q", updateClaude.Doc())
	}
	if maxCost.Reserved() == "" || configDir.Reserved() == "" || updateClaude.Reserved() != "" {
		t.Error("reserved marks are wrong")
	}
	if errs := decl.Check(declOf(sampleKeys...)); len(errs) != 0 {
		t.Errorf("the sample keys fail the declaration check: %v", errs)
	}
}

func declOf(keys ...decl.Key) *decl.Decl {
	d := decl.New("sample")
	d.Key(keys...)
	return d
}

func mustPanic(t *testing.T, what string, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: no panic", what)
		}
	}()
	f()
}

func TestADeclarationThatCannotHoldIsRefusedAtOnce(t *testing.T) {
	mustPanic(t, "bad duration default", func() { settings.Duration("a.b", "soon", decl.Host) })
	mustPanic(t, "check of another type", func() { settings.Int("a.b", 1, decl.Host, settings.Min(time.Second)) })
	mustPanic(t, "choices on a number", func() { settings.Int("a.b", 1, decl.Host, settings.OneOf("x")) })
	mustPanic(t, "default outside its own check", func() { settings.Int("a.b", 0, decl.Host, settings.Min(1)) })
	mustPanic(t, "dynamic default without text", func() { settings.String("a.b", "", decl.Host).DefaultFrom("", nil) })
}

func TestTheRegistryRefusesKeysThatCollide(t *testing.T) {
	a := settings.Int("limits.x", 1, decl.Host)
	cases := map[string][]decl.Key{
		"twice":                                {a, settings.Int("limits.x", 2, decl.Host)},
		"one inside the other":                 {a, settings.Int("limits.x.y", 2, decl.Host)},
		"folder key without the folder prefix": {settings.Int("capacity", 1, decl.Folder)},
		"rules key without the rules prefix":   {settings.Int("dispatch", 1, decl.Rules)},
		"host key with the folder prefix":      {settings.Int("folder.x", 1, decl.Host)},
		"entry key outside the entry table":    {settings.Int("limits.y", 1, decl.Entry)},
		"a key of another package":             {fakeKey{}},
		"schema":                               {settings.Int("schema", 1, decl.Host)},
	}
	for name, keys := range cases {
		if _, err := settings.NewRegistry(keys...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := settings.NewRegistry(settings.Keys()...); err != nil {
		t.Errorf("the package's own keys: %v", err)
	}
}

type fakeKey struct{}

func (fakeKey) Name() string             { return "fake.key" }
func (fakeKey) Scope() decl.Scope        { return decl.Host }
func (fakeKey) Confirm() decl.Confirm    { return decl.AtOnce }
func (fakeKey) Effect() decl.Effect      { return decl.Now }
func (fakeKey) Default() string          { return "1" }
func (fakeKey) Doc() string              { return "" }
func (fakeKey) OffAllowed() bool         { return false }
func (fakeKey) Reserved() string         { return "" }
func (fakeKey) Values() string           { return "text" }
func (fakeKey) Details() string          { return "" }
func (fakeKey) Examples() []decl.Example { return nil }

func TestTypedTextOfAValue(t *testing.T) {
	cases := []struct {
		key  decl.Key
		in   string
		want string
	}{
		{checkInterval, `12h`, `"12h"`},
		{checkInterval, `"12h"`, `"12h"`},
		{logRetention, `off`, `"off"`},
		{ratePerMinute, `30`, `30`},
		{ratePerMinute, `off`, `"off"`},
		{protectFiles, `false`, `false`},
		{extraFlags, `["--verbose", "--x"]`, `["--verbose", "--x"]`},
		{folderExpires, `{ at = "2027-01-01T00:00:00+08:00", action = "disable" }`,
			`{ action = "disable", at = "2027-01-01T00:00:00+08:00" }`},
		{maxCost, `2`, `2.0`},
		{updateClaude, `off`, `"off"`},
		// A text key takes text that TOML would read as a time or a number.
		{settings.String("test.at", "", decl.Host), `03:00`, `"03:00"`},
		{settings.String("test.word", "", decl.Host), `12`, `"12"`},
	}
	for _, c := range cases {
		got, err := settings.ParseText(c.key, c.in)
		if err != nil || got != c.want {
			t.Errorf("%s %s: got %s, %v; want %s", c.key.Name(), c.in, got, err, c.want)
		}
	}
	bad := []struct {
		key decl.Key
		in  string
	}{
		{checkInterval, `-1h`}, {checkInterval, `0s`}, {checkInterval, `often`}, {usageInterval, `1m`},
		{ratePerMinute, `0`}, {ratePerMinute, `many`}, {updateClaude, `sometimes`}, {protectFiles, `yes`},
		{remindDays, `[7, "x"]`}, {readsPerHour, `1.5`},
	}
	for _, c := range bad {
		if got, err := settings.ParseText(c.key, c.in); err == nil {
			t.Errorf("%s %s: accepted as %s", c.key.Name(), c.in, got)
		} else if !strings.Contains(err.Error(), c.key.Name()) {
			t.Errorf("%s %s: the error does not name the key: %v", c.key.Name(), c.in, err)
		}
	}
	if _, err := settings.ParseText(fakeKey{}, "1"); err == nil {
		t.Error("a key of another package was accepted")
	}
}

func TestValueText(t *testing.T) {
	if got := checkInterval.Text(90 * time.Minute); got != `"90m"` {
		t.Errorf("duration text %s", got)
	}
	if got := ratePerMinute.Text(settings.Off[int]()); got != `"off"` {
		t.Errorf("off text %s", got)
	}
	if got := folderExpires.Text(settings.Opt[expiry]{}); got != "" {
		t.Errorf("unset text %q", got)
	}
	if got := remindDays.Text([]int{2}); got != `[2]` {
		t.Errorf("list text %s", got)
	}
	if got := untargeted.Text("a \"b\"\n"); got != `"a \"b\"\n"` {
		t.Errorf("string text %s", got)
	}
}

func TestChecksOfEveryKind(t *testing.T) {
	odd := settings.Int("limits.odd", 1, decl.Host, settings.Max(9), settings.Valid(func(n int) error {
		if n%2 == 0 {
			return errors.New("must be odd")
		}
		return nil
	}))
	names := settings.Strings("blacklist.names", nil, decl.Host, settings.OneOf("a", "b"))
	ratio := settings.Float("limits.ratio", 0.5, decl.Host, settings.Max(float64(1)))
	cases := []struct {
		key decl.Key
		in  string
		ok  bool
	}{
		{odd, "3", true}, {odd, "4", false}, {odd, "11", false},
		{names, `["a", "b"]`, true}, {names, `["a", "c"]`, false}, {names, `"a"`, false},
		{ratio, "0.25", true}, {ratio, "2", false}, {ratio, `"x"`, false}, {ratio, "true", false},
		{protectFiles, `[true]`, false}, {extraFlags, `{ a = 1 }`, false}, {folderExpires, `[[1]]`, false},
	}
	for _, c := range cases {
		if _, err := settings.ParseText(c.key, c.in); (err == nil) != c.ok {
			t.Errorf("%s %s: error %v", c.key.Name(), c.in, err)
		}
	}
	if got := restartAfter.Text(1500 * time.Millisecond); got != `"1.5s"` {
		t.Errorf("duration text %s", got)
	}
	if got := restartAfter.Text(45 * time.Second); got != `"45s"` {
		t.Errorf("duration text %s", got)
	}
}

func TestADurationDefaultIsShownInTheFormItsValuesAreWritten(t *testing.T) {
	if got := settings.Duration("t.a", "60s", decl.Host).Default(); got != `"1m"` {
		t.Errorf("60s shows as %s", got)
	}
	if got := settings.DurationOrOff("t.b", "180s", decl.Host).Default(); got != `"3m"` {
		t.Errorf("180s shows as %s", got)
	}
	if got := settings.DurationOrOff("t.c", "off", decl.Host).Default(); got != `"off"` {
		t.Errorf("off shows as %s", got)
	}
}

func TestADurationInDaysIsAcceptedAndKeptInTheSettingsForm(t *testing.T) {
	keep := settings.Duration("t.keep", "2160h", decl.Host)
	got, err := settings.ParseText(keep, "90d")
	if err != nil || got != `"2160h"` {
		t.Errorf("90d reads as %s (%v), want \"2160h\"", got, err)
	}
	if got, err := settings.ParseText(keep, "1d12h"); err != nil || got != `"36h"` {
		t.Errorf("1d12h reads as %s (%v), want \"36h\"", got, err)
	}
	if _, err := settings.ParseText(keep, "xd"); err == nil {
		t.Error("xd is taken as a duration")
	}
	if d, err := settings.ParseDuration("2d"); err != nil || d != 48*time.Hour {
		t.Errorf("ParseDuration(2d) = %v, %v", d, err)
	}
}

// A reserved key written into a file by hand is refused as reserved, as the
// settings command refuses it, so the file is not applied.
func TestAReservedKeyWrittenIntoAFileIsRefusedAsReserved(t *testing.T) {
	for _, tc := range []struct {
		file settings.File
		text string
		key  string
	}{
		{settings.HostFile, "[runs]\nmax_cost_usd = 2.0\n", "runs.max_cost_usd"},
		{settings.FoldersFile, "[[folder]]\nshort = \"web\"\npath = \"/w\"\nconfig_dir = \"/c\"\n", "folder.web.config_dir"},
	} {
		set, rep := registry(t).Parse(map[settings.File][]byte{tc.file: []byte(tc.text)})
		if set != nil || len(rep.Problems) != 1 || rep.Problems[0].Key != tc.key ||
			!strings.Contains(rep.Problems[0].Reason, "reserved") {
			t.Errorf("%s: problems %v", tc.key, rep.Problems)
		}
	}
}

func TestValuesSaysWhatAKeyTakes(t *testing.T) {
	pairs := settings.Items("t.parent", []any{}, decl.Host, settings.Takes("a list of tables"))
	for want, k := range map[string]decl.Key{
		"`true` or `false`":                      settings.Bool("t.a", true, decl.Host),
		"`a`, `b` or `c`":                        settings.String("t.b", "a", decl.Host, settings.OneOf("a", "b", "c")),
		"text":                                   settings.String("t.c", "", decl.Host),
		"a whole number from 1 to 100, or `off`": settings.IntOrOff("t.d", settings.On(5), decl.Host, settings.Min(1), settings.Max(100)),
		"a length of time, at least 1d":          settings.Duration("t.e", "48h", decl.Host, settings.Min(24*time.Hour)),
		"a length of time":                       settings.Duration("t.f", "48h", decl.Host, settings.Min(time.Duration(0))),
		"a list of tables":                       settings.Inherit("folder.t", decl.Folder, pairs),
		"a number, at most 1":                    settings.Float("t.g", 0.5, decl.Host, settings.Max(float64(1))),
	} {
		if got := k.Values(); got != want {
			t.Errorf("%s: %q, want %q", k.Name(), got, want)
		}
	}
}

func TestAnExampleIsTheCommandLineThatSetsTheKey(t *testing.T) {
	k := settings.Bool("folder.t", true, decl.Folder, settings.Example("false", "Turn it off."))
	want := decl.Example{Line: "nestbox settings set folder.t false --folder notes", Doc: "Turn it off."}
	if got := k.Examples(); len(got) != 1 || got[0] != want {
		t.Errorf("%+v, want %+v", got, want)
	}
}

func TestOneTextOrAListOfThem(t *testing.T) {
	way := settings.Texts("test.way", []string{"off"}, decl.Host, settings.OneOf("off", "turn"))
	of := settings.Texts("test.of", nil, decl.Host, settings.DefaultText("unset"))
	for _, c := range []struct {
		key         decl.Key
		typed, want string // "" for one that is refused
	}{
		{way, "turn", `"turn"`}, {way, `["turn"]`, `"turn"`}, {way, `["off", "turn"]`, `["off", "turn"]`}, {way, "other", ""}, {way, "3", ""},
		{of, "git", `"git"`}, {of, "git, docs", `["git", "docs"]`}, {of, "[]", "[]"},
	} {
		got, err := settings.ParseTyped(c.key, c.typed)
		if (err != nil) != (c.want == "") || err == nil && got != c.want {
			t.Errorf("%s = %s: %q %v, want %q", c.key.Name(), c.typed, got, err, c.want)
		}
	}
	if form, choices := way.Form(); form != settings.FormChoice || len(choices) != 2 {
		t.Errorf("a menu shows %s %q", form, choices)
	}
	if form, _ := of.Form(); form != settings.FormList || of.Values() != "a text or a list of texts" || way.Default() != `"off"` {
		t.Errorf("%s, %s, %s", form, of.Values(), way.Default())
	}
}
