package cli

import (
	"bufio"
	"encoding/json"
	"strings"

	"nestbox/internal/api"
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
func (r *run) codeFollow(c command, op decl.Op, data json.RawMessage, f codeFollowUp) int {
	codeOp := f.CodeOp
	if code := r.show(c, op, data); code != api.ExitOK {
		return code
	}
	r.hear()
	r.prose().Prompt("Paste the code the page shows (press Enter to give none): ")
	line, ok := r.readLine(bufio.NewReader(r.env.Stdin))
	r.prose().Break()
	code := strings.TrimSpace(line)
	if !ok || code == "" {
		if f.CancelOp != "" {
			// The operation waiting for the code ends now, not at its own timeout.
			_, _ = r.call(f.CancelOp, struct{}{})
		}
		r.errf("No code was given; nothing changed.")
		return api.ExitError
	}
	resp, err := r.call(codeOp, codeArgs{Code: code})
	if err != nil {
		return r.callFailed(err)
	}
	r.notices(resp)
	if !resp.OK {
		return r.refused(resp)
	}
	return r.show(c, op, resp.Data)
}
