package extension

import "encoding/json"

// OpRequest is what an extension's program asks of nestbox by nestbox api: one envelope of
// the contract, whatever its type.
const OpRequest = "api_request"

// RequestArgs are a request and who makes it.
type RequestArgs struct {
	Extension  string `json:"extension"`
	Credential string `json:"credential"`
	// Request is the envelope as the extension wrote it.
	Request json.RawMessage `json:"request"`
}

// RequestReply is the answer, also to a request that is refused.
type RequestReply struct {
	Answer json.RawMessage `json:"answer" doc:"the envelope answer"`
}
