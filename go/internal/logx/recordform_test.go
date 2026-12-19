package logx

import (
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestTheDocumentedFormHasEveryFieldOfARecord(t *testing.T) {
	form := reflect.TypeFor[RecordForm]()
	documented := map[string]bool{}
	for i := range form.NumField() {
		name, _, _ := strings.Cut(form.Field(i).Tag.Get("json"), ",")
		documented[name] = true
	}
	if !maps.Equal(documented, fieldNames) {
		t.Errorf("documented %v, written %v", documented, fieldNames)
	}
}
