package decl

import (
	"strings"
	"testing"
)

func TestAToolHasTheNameOfItsCommand(t *testing.T) {
	list := &List{Columns: []Column{{Head: "ID", Field: "id"}}}
	for _, x := range []struct {
		c    Command
		want string
	}{
		{Command{Name: "events ack", Kind: CommandAction}, "events_ack"},
		{Command{Name: "usage history", Kind: CommandQuery, List: list}, "usage_history"},
		{Command{Name: "settings claude-set", Kind: CommandChange}, "settings_claude_set"},
		{Command{Name: "sessions", Kind: CommandQuery, List: list}, "sessions_list"},
		{Command{Name: "status", Kind: CommandQuery}, "status_show"},
		{Command{Name: "update", Kind: CommandAction}, "update_run"},
		{Command{Name: "restart", Kind: CommandAction, Group: "folders"}, "folder_restart"},
		{Command{Name: "folders", Kind: CommandQuery, Group: "folders", List: list}, "folders_list"},
	} {
		if got := x.c.ToolName(); got != x.want {
			t.Errorf("nestbox %s: %q, want %q", x.c.Name, got, x.want)
		}
	}
}

func TestCheckFindsAToolOffTheRuleForItsName(t *testing.T) {
	for _, x := range []struct {
		name string
		tool Tool
		want string // "" for none
	}{
		{"as its command", Tool{Name: "status_show", Op: "status_show", Command: "status"}, ""},
		{"alone", Tool{Name: "status_ask", Op: "status_ask", Alone: "a session asks"}, ""},
		{"the question about itself", Tool{Name: "whoami", Op: "whoami", Alone: "a session asks"}, ""},
		{"verb first", Tool{Name: "show_status", Op: "show_status", Command: "status"}, `by its command "status" its name is "status_show"`},
		{"another operation", Tool{Name: "status_show", Op: "status_ask", Command: "status"}, `its operation "status_ask" has another name`},
		{"neither", Tool{Name: "status_ask", Op: "status_ask"}, "names no command and does not say why"},
		{"both", Tool{Name: "status_show", Op: "status_show", Command: "status", Alone: "x"}, "and says that there is none"},
		{"no such command", Tool{Name: "status_ask", Op: "status_ask", Command: "state"}, `command "state" is not declared`},
		{"alone in another group", Tool{Name: "ask_it", Op: "ask_it", Alone: "a session asks"}, "begins with its group, status_"},
	} {
		d := New("status")
		for _, op := range []string{"status_show", "status_ask", "show_status", "ask_it", "whoami"} {
			d.Op(Op{Name: op, Kind: Query})
		}
		d.Command(Command{Name: "status", Kind: CommandQuery, Op: "status_show", Examples: []Example{{Line: "nestbox status", Doc: "Show it."}}})
		x.tool.Group, x.tool.Description = "status", "Show the state."
		d.Tool(x.tool)
		got := joined(Check(d))
		if x.want == "" && got != "" || !strings.Contains(got, x.want) {
			t.Errorf("%s: %q, want %q", x.name, got, x.want)
		}
	}
}
