package inbox

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/inbox/items"
)

// The tool by which a session asks for its messages offers every declared way, each with
// what it does, and no other.
func TestTheToolOffersEveryDeclaredWay(t *testing.T) {
	d := decl.New("inbox")
	(&Module{}).Declare(d)
	tools := d.Tools()
	i := slices.IndexFunc(tools, func(x decl.Tool) bool { return x.Name == OpSubscribe })
	var schema struct {
		Properties struct {
			Items struct {
				Items struct {
					Properties struct {
						Way struct {
							Enum        []string
							Description string
						}
					}
				}
			}
		}
	}
	b, err := json.Marshal(tools[i].Schema)
	if err != nil || json.Unmarshal(b, &schema) != nil {
		t.Fatalf("%s %v", b, err)
	}
	way := schema.Properties.Items.Items.Properties.Way
	var names, says []string
	for _, w := range items.Ways {
		names, says = append(names, w.Name), append(says, w.Name+": "+w.Asked)
	}
	if !slices.Equal(way.Enum, names) || way.Description != strings.Join(says, "; ")+"." {
		t.Errorf("offered %v, %q", way.Enum, way.Description)
	}
}
