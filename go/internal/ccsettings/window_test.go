package ccsettings

import "testing"

func resolve(env, model string, used int64, files ...[2]string) AutoCompactWindow {
	return ResolveAutoCompactWindow(WindowInput{Env: env, Settings: Combine(levels(files...), nil, ""), Model: model, Used: used})
}

func TestTheVariableWinsOverEverySetting(t *testing.T) {
	got := resolve("300000", "claude-opus-4-8", 1000,
		[2]string{"user", `{"autoCompactWindow":500000,"modelSettings":{"claude-opus-4-8":{"autoCompactWindow":600000}}}`})
	if got != (AutoCompactWindow{300_000, WindowEnv}) {
		t.Errorf("got %+v", got)
	}
}

func TestTheModelsEntryComesBeforeTheTopLevelKeyAtTheSameLevel(t *testing.T) {
	got := resolve("", "claude-opus-4-8", 1000,
		[2]string{"user", `{"autoCompactWindow":500000,"modelSettings":{"claude-opus-4-8":{"autoCompactWindow":600000}}}`})
	if got != (AutoCompactWindow{600_000, WindowModelSetting}) {
		t.Errorf("got %+v", got)
	}
}

func TestAHigherLevelsTopLevelKeyBeatsALowerLevelsModelEntry(t *testing.T) {
	got := resolve("", "claude-opus-4-8", 1000,
		[2]string{"local", `{"autoCompactWindow":250000}`},
		[2]string{"user", `{"modelSettings":{"claude-opus-4-8":{"autoCompactWindow":600000}}}`})
	if got != (AutoCompactWindow{250_000, WindowSetting}) {
		t.Errorf("got %+v", got)
	}
}

func TestAModelEntryForAnotherModelIsNotUsed(t *testing.T) {
	got := resolve("", "claude-opus-4-8", 1000,
		[2]string{"user", `{"modelSettings":{"claude-sonnet-5":{"autoCompactWindow":600000}}}`})
	if got != (AutoCompactWindow{400_000, WindowDefault}) {
		t.Errorf("got %+v", got)
	}
}

func TestNothingSetGivesTheDefaultOfTheModel(t *testing.T) {
	if got := resolve("", "claude-opus-4-8", 1, [2]string{"user", `{}`}); got != (AutoCompactWindow{400_000, WindowDefault}) {
		t.Errorf("a 1M model: %+v", got)
	}
	if got := resolve("", "claude-opus-4-6", 1); got != (AutoCompactWindow{200_000, WindowDefault}) {
		t.Errorf("a 200K model: %+v", got)
	}
	if got := resolve("", "claude-opus-4-6-20260101", 1); got != (AutoCompactWindow{200_000, WindowDefault}) {
		t.Errorf("a dated id: %+v", got)
	}
	if got := resolve("", "claude-opus-4-6[1m]", 1); got != (AutoCompactWindow{400_000, WindowDefault}) {
		t.Errorf("the 1M variant of a 200K model: %+v", got)
	}
}

func TestTheValueAutoMeansTheDefault(t *testing.T) {
	if got := resolve("auto", "claude-opus-4-8", 1, [2]string{"user", `{"autoCompactWindow":500000}`}); got != (AutoCompactWindow{400_000, WindowDefault}) {
		t.Errorf("variable: %+v", got)
	}
	if got := resolve("", "claude-opus-4-8", 1, [2]string{"user", `{"autoCompactWindow":"auto"}`}); got != (AutoCompactWindow{400_000, WindowDefault}) {
		t.Errorf("setting: %+v", got)
	}
}

func TestAValueAboveTheModelsWindowIsCappedAtIt(t *testing.T) {
	if got := resolve("5000000", "claude-opus-4-8", 1); got != (AutoCompactWindow{1_000_000, WindowEnv}) {
		t.Errorf("got %+v", got)
	}
	if got := resolve("", "claude-sonnet-4-6", 1, [2]string{"user", `{"autoCompactWindow":900000}`}); got != (AutoCompactWindow{200_000, WindowSetting}) {
		t.Errorf("got %+v", got)
	}
}

func TestAnUnusableValueIsSkippedForTheNextSource(t *testing.T) {
	got := resolve("lots", "claude-opus-4-8", 1, [2]string{"user", `{"autoCompactWindow":"350000"}`})
	if got != (AutoCompactWindow{350_000, WindowSetting}) {
		t.Errorf("got %+v", got)
	}
	got = resolve("", "claude-opus-4-8", 1,
		[2]string{"local", `{"modelSettings":{"claude-opus-4-8":{"autoCompactWindow":"x"}}}`},
		[2]string{"user", `{"autoCompactWindow":300000}`})
	if got != (AutoCompactWindow{300_000, WindowSetting}) {
		t.Errorf("model entry unusable: %+v", got)
	}
	if got := resolve("0", "claude-opus-4-8", 1); got.Source != WindowDefault {
		t.Errorf("zero: %+v", got)
	}
}

func TestAnUnknownModelHasNoDefaultButKeepsAGivenValue(t *testing.T) {
	if got := resolve("", "claude-unheard-9", 1); got != (AutoCompactWindow{0, WindowUnknown}) {
		t.Errorf("no value: %+v", got)
	}
	if got := resolve("123456", "claude-unheard-9", 1); got != (AutoCompactWindow{123_456, WindowEnv}) {
		t.Errorf("a value: %+v", got)
	}
	if got := resolve("", "", 1); got.Source != WindowUnknown {
		t.Errorf("no model: %+v", got)
	}
}

func TestTokensAboveTheWindowGiveTheModelsWindowAsRaised(t *testing.T) {
	if got := resolve("", "claude-opus-4-8", 450_000); got != (AutoCompactWindow{1_000_000, WindowRaised}) {
		t.Errorf("default window passed: %+v", got)
	}
	if got := resolve("300000", "claude-opus-4-8", 300_001); got != (AutoCompactWindow{1_000_000, WindowRaised}) {
		t.Errorf("variable passed: %+v", got)
	}
	if got := resolve("", "claude-opus-4-8", 400_000); got.Source != WindowDefault {
		t.Errorf("equal is not above: %+v", got)
	}
	if got := resolve("", "claude-opus-4-6", 250_000); got != (AutoCompactWindow{1_000_000, WindowRaised}) {
		t.Errorf("past a 200K model's own window the 1M variant is in use: %+v", got)
	}
	if got := resolve("", "claude-unheard-9", 5); got.Source != WindowUnknown {
		t.Errorf("unknown model: %+v", got)
	}
	if got := resolve("100", "claude-unheard-9", 500); got != (AutoCompactWindow{100, WindowEnv}) {
		t.Errorf("unknown model cannot be raised: %+v", got)
	}
}

func TestTheTableKnowsTheSixthGenerationAsTwoHundredThousandAndIgnoresADateSuffix(t *testing.T) {
	for model, want := range map[string]int64{
		"claude-opus-4-6": 200_000, "claude-sonnet-4-6-20260101": 200_000, "claude-opus-4-8": 1_000_000,
		"claude-sonnet-5-5": 1_000_000, "claude-opus-4-6[1m]": 1_000_000, " claude-opus-4-8 ": 1_000_000,
	} {
		got, ok := SizesOf(model)
		if !ok || got.Window != want {
			t.Errorf("SizesOf(%q) = %+v, %v; want window %d", model, got, ok, want)
		}
	}
	if _, ok := SizesOf("claude-unheard-9"); ok {
		t.Error("an unknown model has sizes")
	}
}
