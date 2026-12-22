package cli

import (
	"encoding/json"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
)

// codeFollowUp is the part of an action's reply that asks for a code typed
// at the terminal, such as the code a login page shows: the operation the
// code goes to.
type codeFollowUp struct {
	CodeOp string `json:"code_op"`
	// CancelOp, when named, ends the wait on the other side when no code is
	// given.
	CancelOp string `json:"cancel_op"`
}

type codeArgs struct {
	Code string `json:"code"`
}

// codeFollow shows an action's reply, asks for the code it waits for and
// sends it to the operation named; Enter, end of input or a signal give no
// code. The code is never printed.
func codeFollow(r *console.Run, c console.Command, op decl.Op, data json.RawMessage, f codeFollowUp) int {
	codeOp := f.CodeOp
	if code := show(r, c, op, data); code != api.ExitOK {
		return code
	}
	r.Hear()
	r.Prose().Prompt("Paste the code the page shows (press Enter to give none): ")
	line, ok := r.ReadLine()
	r.Prose().Break()
	code := strings.TrimSpace(line)
	if !ok || code == "" {
		if f.CancelOp != "" {
			// The operation waiting for the code ends now, not at its own timeout.
			_, _ = r.Call(f.CancelOp, struct{}{})
		}
		r.Errf("No code was given; nothing changed.")
		return api.ExitError
	}
	resp, err := r.Call(codeOp, codeArgs{Code: code})
	if err != nil {
		return r.CallFailed(err)
	}
	r.Notices(resp)
	if !resp.OK {
		return r.Refused(resp)
	}
	return show(r, c, op, resp.Data)
}
