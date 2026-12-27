package decl

import (
	"fmt"
	"strings"
	"testing"
)

func TestCheckWantsStepsThatLeadToTheFormWrittenAndConvertersOfThem(t *testing.T) {
	run := func(Conversion) error { return nil }
	good := Format{Name: "database", Label: "the database", Where: "state/nestbox.db", Writes: 3, Reads: 3,
		Steps: []Step{{From: 1, Version: "0.4.1"}, {From: 2, Version: "0.5.0"}}}
	with := func(f func(*Format)) Format {
		c := good
		c.Steps = append([]Step{}, good.Steps...)
		f(&c)
		return c
	}
	conv := Converter{Format: "database", From: 1, Converts: []string{"holds"}, Run: run}
	for _, c := range []struct {
		format Format
		conv   Converter
		want   string
	}{
		{good, conv, ""},
		{with(func(f *Format) { f.Steps = f.Steps[1:] }), Converter{Format: "database", From: 2, Converts: []string{"holds"}, Run: run}, ""},
		{with(func(f *Format) { f.Name = "Database" }), Converter{}, "lowercase name"},
		{with(func(f *Format) { f.Where = "" }), conv, "where it lies"},
		{with(func(f *Format) { f.Reads = 2 }), conv, "reads up to 2"},
		{with(func(f *Format) { f.Steps = f.Steps[:1] }), conv, "one by one to form 3"},
		{with(func(f *Format) { f.Steps[0].Version = "" }), conv, "oldest version"},
		{good, Converter{Format: "database", From: 3, Converts: []string{"holds"}, Run: run}, "from form 3"},
		{good, Converter{Format: "settings", From: 1, Converts: []string{"holds"}, Run: run}, `"settings" from form 1`},
		{good, Converter{Format: "database", From: 1, Run: run}, "names nothing"},
	} {
		d := New("core")
		d.Format(c.format)
		if c.conv.Format != "" {
			d.Converter(c.conv)
		}
		got := fmt.Sprint(Check(d))
		if c.want == "" && got != "[]" || !strings.Contains(got, c.want) {
			t.Errorf("%+v, converter from %d: %s, want %q", c.format, c.conv.From, got, c.want)
		}
	}
	a, b := New("a"), New("b")
	a.Format(good)
	b.Format(good)
	if got := fmt.Sprint(Check(a, b)); !strings.Contains(got, `format "database" is declared by a and b`) {
		t.Errorf("declared twice: %s", got)
	}
}

func TestTheFormsOfAHostSayWhetherToConvert(t *testing.T) {
	form := func(name string, present bool, form int) HostForm {
		return HostForm{Name: name, Found: Found{Present: present, Form: form}, Reads: 3, Writes: 3, ConvertsFrom: 2}
	}
	for _, c := range []struct {
		forms       HostForms
		convert     bool
		newer, past string
	}{
		{HostForms{form("a", false, 0), form("b", true, 3)}, false, "", ""},
		{HostForms{form("a", true, 2), form("b", true, 3)}, true, "", ""},
		{HostForms{form("a", true, 2), form("b", true, 4)}, false, "b", ""},
		{HostForms{form("a", true, 1), form("b", true, 2)}, false, "", "a"},
		{HostForms{form("a", true, 0), form("b", true, 9)}, false, "b", "a"},
	} {
		names := func(h HostForms) string {
			var out []string
			for _, f := range h {
				out = append(out, f.Name)
			}
			return strings.Join(out, ",")
		}
		if got := c.forms.NeedConversion(); got != c.convert {
			t.Errorf("%+v: needs a conversion %v, want %v", c.forms, got, c.convert)
		}
		if n, o := names(c.forms.TooNew()), names(c.forms.TooOld()); n != c.newer || o != c.past {
			t.Errorf("%+v: too new %q and too old %q, want %q and %q", c.forms, n, o, c.newer, c.past)
		}
	}
}
