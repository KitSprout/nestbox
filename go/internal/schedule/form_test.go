package schedule_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/schedule"
)

var all = []schedule.Field{schedule.At, schedule.Days, schedule.Every, schedule.After, schedule.CatchUp}

func ptr[T any](v T) *T { return &v }

func TestEachFieldIsReadAndWrittenAgain(t *testing.T) {
	for _, c := range []struct {
		table map[string]any
		want  schedule.Schedule
	}{
		{map[string]any{"at": "00:00"}, schedule.Schedule{At: []int{0}, CatchUp: true}},
		{map[string]any{"at": []any{"09:00", "18:30"}, "days": []any{"mon", "sun"}},
			schedule.Schedule{At: []int{540, 1110}, Days: []time.Weekday{time.Monday, time.Sunday}, CatchUp: true}},
		{map[string]any{"every": "30m"}, schedule.Schedule{Every: 30 * time.Minute, CatchUp: true}},
		{map[string]any{"every": "6h", "catch_up": false}, schedule.Schedule{Every: 6 * time.Hour}},
		{map[string]any{"every": "1h30m"}, schedule.Schedule{Every: 90 * time.Minute, CatchUp: true}},
		{map[string]any{"after": "0"}, schedule.Schedule{After: ptr(time.Duration(0)), CatchUp: true}},
		{map[string]any{"after": "10m30s"}, schedule.Schedule{After: ptr(10*time.Minute + 30*time.Second), CatchUp: true}},
	} {
		s, err := schedule.Read(c.table, all...)
		if err != nil || !reflect.DeepEqual(s, c.want) {
			t.Errorf("%v: read %+v, %v", c.table, s, err)
		}
		if w := s.Table(); !reflect.DeepEqual(w, c.table) {
			t.Errorf("%v: written %v", c.table, w)
		}
	}
}

func TestTimesAndDaysAreReadInEveryOrder(t *testing.T) {
	s, err := schedule.Read(map[string]any{"at": []any{"18:00", "09:00", "18:00"}, "days": []any{"sun", "wed", "mon", "wed"}, "catch_up": true}, all...)
	want := schedule.Schedule{At: []int{540, 1080}, Days: []time.Weekday{time.Monday, time.Wednesday, time.Sunday}, CatchUp: true}
	if err != nil || !reflect.DeepEqual(s, want) {
		t.Errorf("read %+v, %v", s, err)
	}
	if s, err = schedule.Read(map[string]any{"at": []string{"23:59"}, "days": []string{"fri"}}, all...); err != nil || len(s.Days) != 1 || s.At[0] != 1439 {
		t.Errorf("lists of texts: %+v, %v", s, err)
	}
}

func TestWhatIsNoScheduleIsRefused(t *testing.T) {
	for _, c := range []struct {
		table map[string]any
		want  string
	}{
		{map[string]any{}, "exactly one of these fields is needed: at, every, after"},
		{map[string]any{"catch_up": false}, "exactly one of these fields is needed: at, every, after"},
		{map[string]any{"at": "09:00", "every": "1h"}, "at and every do not go together"},
		{map[string]any{"every": "1h", "after": "0"}, "every and after do not go together"},
		{map[string]any{"every": "1h", "days": []any{"mon"}}, "days goes with at"},
		{map[string]any{"days": []any{"mon"}}, "exactly one of these fields is needed: at, every, after"},
		{map[string]any{"cron": "* * * * *"}, `no field "cron" (the fields are at, days, every, after, catch_up)`},
		{map[string]any{"at": "24:00"}, `at "24:00" is no time of day; write it as HH:MM, such as "09:00"`},
		{map[string]any{"at": "9:00"}, `at "9:00" is no time of day; write it as "09:00"`},
		{map[string]any{"at": "09:60"}, `at "09:60" is no time of day`},
		{map[string]any{"at": []any{}}, "at names no time of day"},
		{map[string]any{"at": 9}, "at must be text or a list of texts"},
		{map[string]any{"at": []any{9}}, "at must be text or a list of texts"},
		{map[string]any{"at": "09:00", "days": []any{}}, "days names no day"},
		{map[string]any{"at": "09:00", "days": []any{"monday"}}, `days "monday" is not mon, tue, wed, thu, fri, sat or sun`},
		{map[string]any{"at": "09:00", "days": "mon"}, "days must be a list of texts"},
		{map[string]any{"at": "09:00", "days": []any{1}}, "days must be a list of texts"},
		{map[string]any{"every": "often"}, `every is a duration, such as "30m"`},
		{map[string]any{"every": 30}, `every is a duration, such as "30m"`},
		{map[string]any{"every": "0"}, "every must be more than 0"},
		{map[string]any{"after": "soon"}, `after is a duration, such as "30m"`},
		{map[string]any{"after": "-1h"}, "after must not be less than 0"},
		{map[string]any{"at": "09:00", "catch_up": "no"}, "catch_up is true or false"},
	} {
		if _, err := schedule.Read(c.table, all...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.table, err, c.want)
		}
	}
}

// Each use names the fields it takes, and one it does not take is refused in the
// same words whether the schedule is written or made in the program.
func TestAUseRefusesTheFieldsItDoesNotTake(t *testing.T) {
	for _, c := range []struct {
		takes []schedule.Field
		table map[string]any
		want  string // "" where it is taken
	}{
		{[]schedule.Field{schedule.At}, map[string]any{"at": "09:00"}, ""},
		{[]schedule.Field{schedule.At}, map[string]any{"at": "09:00", "days": []any{"mon"}}, `the field "days" is not taken here (the fields are at)`},
		{[]schedule.Field{schedule.At}, map[string]any{"every": "1h"}, `the field "every" is not taken here (the fields are at)`},
		{[]schedule.Field{schedule.Every}, map[string]any{"at": "09:00"}, `the field "at" is not taken here (the fields are every)`},
		{[]schedule.Field{schedule.At, schedule.Days, schedule.Every}, map[string]any{"after": "0"}, `the field "after" is not taken here (the fields are at, days, every)`},
		{[]schedule.Field{schedule.At, schedule.Every}, map[string]any{"every": "1h", "catch_up": false}, `the field "catch_up" is not taken here (the fields are at, every)`},
	} {
		_, read := schedule.Read(c.table, c.takes...)
		s, err := schedule.Read(c.table, all...)
		if err != nil {
			t.Fatal(err)
		}
		made := s.Check(c.takes...)
		for _, err := range []error{read, made} {
			if c.want == "" && err != nil || c.want != "" && (err == nil || err.Error() != c.want) {
				t.Errorf("%v with %v: %v, want %q", c.table, c.takes, err, c.want)
			}
		}
	}
	if err := (schedule.Schedule{At: []int{1440}, CatchUp: true}).Check(all...); err == nil {
		t.Error("24:00 was taken")
	}
	if err := (schedule.Schedule{Every: -time.Hour, CatchUp: true}).Check(all...); err == nil {
		t.Error("an interval below 0 was taken")
	}
}
