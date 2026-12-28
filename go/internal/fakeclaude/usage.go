package fakeclaude

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// usageMode imitates `claude -p --input-format stream-json` answering the
// control requests of a usage read: it reads its input to the end, then
// answers each request and ends with its exit code. The default answer has
// one weekly row and a session that spent nothing.
func usageMode(c Control, args []string) {
	b, _ := io.ReadAll(os.Stdin)
	in := strings.TrimSuffix(string(b), "\n")
	begin(c, "usage", args, in)
	u := c.Usage
	switch {
	case u.Silent:
	case u.Stream != "":
		if b, err := os.ReadFile(u.Stream); err == nil {
			_, _ = os.Stdout.Write(b)
		}
	default:
		for _, line := range strings.Split(in, "\n") {
			var q struct {
				ID      string `json:"request_id"`
				Request struct {
					Subtype string `json:"subtype"`
				} `json:"request"`
			}
			if json.Unmarshal([]byte(line), &q) != nil {
				continue
			}
			id := inString(q.ID)
			switch q.Request.Subtype {
			case "initialize":
				fmt.Println(fill("usage_answer/start", "id", id))
			case "get_binary_version":
				fmt.Println(fill("usage_answer/version", "id", id, "version", inString(c.Version)))
			case "get_usage":
				fmt.Println(fill("usage_answer/usage", "id", id))
			default:
				fmt.Println(fill("usage_answer/unknown", "id", id, "subtype", inString(q.Request.Subtype)))
			}
		}
	}
	os.Exit(u.ExitCode)
}
