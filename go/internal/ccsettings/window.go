package ccsettings

// The auto-compact window of a session: how full its context may get
// before Claude Code compacts. Claude Code takes it, highest first, from the
// variable CLAUDE_CODE_AUTO_COMPACT_WINDOW, the model's own entry in the
// settings and the settings' top-level key, and otherwise uses a default of
// the model; it never passes the model's context window. Claude Code raises
// the window for one session without writing anything, so a session
// whose tokens pass the resolved window is shown against the model's window.

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Where a window came from.
const (
	WindowEnv          = "env"           // the variable in the service's launch environment
	WindowModelSetting = "model_setting" // modelSettings.<model>.autoCompactWindow
	WindowSetting      = "setting"       // the top-level autoCompactWindow
	WindowDefault      = "default"       // Claude Code's default for the model, or the value auto
	WindowRaised       = "raised"        // the tokens passed the window: the model's window
	WindowUnknown      = "unknown"       // no value is set and the model is not in the table
)

// WindowEnvVar is the variable that sets the window.
const WindowEnvVar = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"

const (
	settingWindowKey   = "autoCompactWindow"
	settingModelsKey   = "modelSettings"
	oneMillionSuffix   = "[1m]"
	autoValue          = "auto"
	oneMillionTokens   = 1_000_000
	twoHundredKTokens  = 200_000
	fourHundredKTokens = 400_000
)

// ModelSizes is what is known of a model: its context window and the
// auto-compact window Claude Code uses for it when none is set, in tokens.
type ModelSizes struct{ Window, Default int64 }

var (
	oneMillion = ModelSizes{oneMillionTokens, fourHundredKTokens}
	twoHundred = ModelSizes{twoHundredKTokens, twoHundredKTokens}
)

// modelContextSizes is each model's sizes by the model id Claude Code writes
// in a transcript, without a date suffix. A model that is not listed has
// unknown sizes.
//
//nestbox:fixed model_context_sizes
var modelContextSizes = map[string]ModelSizes{
	"claude-fable-5-2":  oneMillion,
	"claude-fable-5-1":  oneMillion,
	"claude-fable-5":    oneMillion,
	"claude-mythos-5-2": oneMillion,
	"claude-mythos-5-1": oneMillion,
	"claude-mythos-5":   oneMillion,
	"claude-opus-5-5":   oneMillion,
	"claude-opus-5":     oneMillion,
	"claude-opus-4-8":   oneMillion,
	"claude-opus-4-7":   oneMillion,
	"claude-opus-4-6":   twoHundred,
	"claude-opus-4-5":   twoHundred,
	"claude-opus-4-1":   twoHundred,
	"claude-opus-4":     twoHundred,
	"claude-sonnet-5-5": oneMillion,
	"claude-sonnet-5":   oneMillion,
	"claude-sonnet-4-6": twoHundred,
	"claude-sonnet-4-5": twoHundred,
	"claude-sonnet-4":   twoHundred,
	"claude-haiku-5-5":  oneMillion,
	"claude-haiku-4-5":  twoHundred,
}

var dateSuffix = regexp.MustCompile(`-\d{8}$`)

// SizesOf is the table's entry for a model id, and false when the model is
// unknown. The suffix of the million-token variant gives that window.
func SizesOf(model string) (ModelSizes, bool) {
	m := strings.TrimSpace(model)
	variant := strings.HasSuffix(m, oneMillionSuffix)
	m = strings.TrimSuffix(m, oneMillionSuffix)
	s, ok := modelContextSizes[m]
	if !ok {
		s, ok = modelContextSizes[dateSuffix.ReplaceAllString(m, "")]
	}
	if ok && variant {
		s = oneMillion
	}
	return s, ok
}

// WindowInput is what the window is worked out from.
type WindowInput struct {
	Env      string    // the variable's value in the service's launch environment, "" when not set
	Settings Effective // the settings in effect for the session's folder
	Model    string    // the model id of the session's last reply
	Used     int64     // the tokens in use at that reply
}

// AutoCompactWindow is a resolved window. Tokens is 0 when Source is
// WindowUnknown.
type AutoCompactWindow struct {
	Tokens int64
	Source string
}

// ResolveAutoCompactWindow works out the window a session is shown
// against, and where it comes from.
func ResolveAutoCompactWindow(in WindowInput) AutoCompactWindow {
	sizes, known := SizesOf(in.Model)
	r := fromConfiguration(in)
	if r.Source == WindowDefault && r.Tokens == 0 {
		if !known {
			return AutoCompactWindow{Source: WindowUnknown}
		}
		r.Tokens = sizes.Default
	}
	if known && r.Tokens > sizes.Window {
		r.Tokens = sizes.Window // never above the model's window
	}
	if known && in.Used > r.Tokens {
		r = AutoCompactWindow{sizes.Window, WindowRaised}
		if in.Used > r.Tokens {
			// More than the model's own window: the million-token variant of
			// a smaller model is in use.
			r.Tokens = oneMillionTokens
		}
	}
	return r
}

// fromConfiguration is the first source that gives a value. Tokens is 0 with
// WindowDefault when none does or the value is auto.
func fromConfiguration(in WindowInput) AutoCompactWindow {
	if v, ok, auto := windowValue(json.RawMessage(strconv.Quote(strings.TrimSpace(in.Env)))); ok {
		return AutoCompactWindow{v, WindowEnv}
	} else if auto {
		return AutoCompactWindow{Source: WindowDefault}
	}
	model, hasModel := in.Settings.modelEntry(in.Model)
	top, hasTop := in.Settings.Setting(settingWindowKey)
	first, second := []Setting(nil), []Setting(nil)
	switch {
	case hasModel && hasTop && in.Settings.rank(top.File) < in.Settings.rank(model.File):
		first, second = []Setting{top}, []Setting{model}
	case hasModel:
		first, second = []Setting{model}, nil
		if hasTop {
			second = []Setting{top}
		}
	case hasTop:
		first = []Setting{top}
	}
	for _, s := range append(first, second...) {
		src := WindowSetting
		if s.Path != settingWindowKey {
			src = WindowModelSetting
		}
		if v, ok, auto := windowValue(s.Value); ok {
			return AutoCompactWindow{v, src}
		} else if auto {
			return AutoCompactWindow{Source: WindowDefault}
		}
	}
	return AutoCompactWindow{Source: WindowDefault}
}

// windowValue reads a window: a positive number, as a JSON number or as text,
// or the text auto. Anything else is not a value.
func windowValue(raw json.RawMessage) (tokens int64, ok, auto bool) {
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		return int64(n), n >= 1, false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return 0, false, false
	}
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, autoValue) {
		return 0, false, true
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil && v >= 1, false
}

// modelEntry is the settings' autoCompactWindow for a model: its id as the
// transcript writes it, else without the variant suffix, else without a date.
func (e Effective) modelEntry(model string) (Setting, bool) {
	m := strings.TrimSpace(model)
	if m == "" {
		return Setting{}, false
	}
	base := strings.TrimSuffix(m, oneMillionSuffix)
	for _, id := range []string{m, base, dateSuffix.ReplaceAllString(base, "")} {
		if s, ok := e.Setting(settingModelsKey + "." + id + "." + settingWindowKey); ok {
			return s, true
		}
	}
	return Setting{}, false
}

// rank is a file's place among the levels, highest first.
func (e Effective) rank(f File) int {
	for i, l := range e.Levels {
		if l.File == f {
			return i
		}
	}
	return len(e.Levels)
}
