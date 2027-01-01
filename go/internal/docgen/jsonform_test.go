package docgen

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
)

type sampleForm struct {
	Name string      `json:"name" doc:"a name"`
	Tags []string    `json:"tags" doc:"words"`
	End  *time.Time  `json:"end" doc:"an end"`
	Note string      `json:"note,omitempty" doc:"a note"`
	Rows []sampleRow `json:"rows" doc:"rows"`
}

type sampleRow struct {
	At   string `json:"at" doc:"when" is:"time or empty"`
	Size int    `json:"size" doc:"a size"`
}

func TestAnAnswerIsHeldToItsDocumentedForm(t *testing.T) {
	c := decl.Command{Name: "sample", JSON: sampleForm{}}
	good := `{"schema":1,"name":"a","tags":["x"],"end":null,"rows":[{"at":"","size":1},{"at":"2026-12-31T09:30:00Z","size":2}],"more":1}`
	if err := CheckJSON(c, []byte(good), false); err != nil {
		t.Errorf("an answer as documented, with a field more: %v", err)
	}
	for from, to := range map[string]string{
		`"schema":1,`: "", `"name":"a"`: `"name":null`, `["x"]`: `[1]`, `"end":null`: `"end":"soon"`, `"size":2`: `"size":"2"`,
		`"tags":["x"],`: "", `"at":""`: `"at":5`,
	} {
		if err := CheckJSON(c, []byte(strings.Replace(good, from, to, 1)), false); err == nil {
			t.Errorf("%s written as %s passes", from, to)
		}
	}
}

func TestAFieldWithoutADescriptionIsAnError(t *testing.T) {
	d := decl.New("test")
	d.Command(decl.Command{Name: "bare", Help: "Bare.", Group: "g", JSON: struct {
		Name string `json:"name"`
	}{}})
	if _, err := jsonForms([]*decl.Decl{d}); err == nil || !strings.Contains(err.Error(), "bare") {
		t.Errorf("error %v", err)
	}
}
