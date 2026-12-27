package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
)

// Roles of the session a tool process runs under, from the service's
// environment.
const (
	RoleEntry  = "entry"
	RoleFolder = "folder"
	RoleHand   = "" // no service: the user opened the session by hand
)

const (
	// firstListWait is how long the process waits for its list before it answers
	// Claude Code: a warden that is there gives it at once.
	firstListWait = 2 * time.Second
	// The wait before the warden is asked again while it does not answer, at first
	// and at most.
	againFirst = time.Second
	againMost  = 30 * time.Second
)

// placeOf is where a session of a role is, as far as its process knows alone: one
// opened by hand may be anywhere, so it is taken to be in no listed folder.
func placeOf(role string) decl.Place {
	return decl.Place{Listed: role != RoleHand, Entry: role == RoleEntry, Hand: role == RoleHand}
}

// follow keeps one request for the list of tools open with the warden, which
// answers once the list is another, and tells Claude Code of each new one; an
// open session so takes up an extension that was added and loses one it may no
// longer run. While the warden does not answer the last list stands. It closes
// first after the first answer, or the first failure.
func (s *server) follow(ctx context.Context, first chan<- struct{}) {
	told := false
	begun := func() {
		if !told {
			told = true
			close(first)
		}
	}
	defer begun()
	defer func() { // a panic here would end the whole server
		if r := recover(); r != nil {
			fmt.Fprintf(s.errw, "nestbox mcp: internal error: %v\n", r)
		}
	}()
	mark, wait := "", againFirst
	for ctx.Err() == nil {
		reply, ok := s.relay.list(ctx, mark)
		if !ok {
			begun()
			if clock.Sleep(ctx, s.env.Clock, wait) != nil {
				return
			}
			wait = min(2*wait, againMost)
			continue
		}
		wait = againFirst
		if reply.Mark == mark {
			continue
		}
		mark = reply.Mark
		s.toolsMu.Lock()
		s.tools = reply.Tools
		s.toolsMu.Unlock()
		if told {
			s.outMu.Lock()
			_, _ = s.env.Stdout.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n"))
			s.outMu.Unlock()
		}
		begun()
	}
}

// list asks the warden for the list of tools once, and waits for as long as the
// warden holds the answer back; false when it gave none.
func (r relay) list(ctx context.Context, mark string) (reply extension.ToolsListReply, ok bool) {
	dctx, cancel := clock.WithTimeout(ctx, r.clk, dialTimeout)
	conn, err := api.Dial(dctx, r.lay.Socket())
	cancel()
	if err != nil {
		return reply, false
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	req, err := api.NewPluginRequest(extension.OpToolsList, r.cid(), extension.ToolsListArgs{Mark: mark})
	if err != nil {
		return reply, false
	}
	resp, err := api.Call(conn, req)
	if err != nil || !resp.OK || resp.WaitingFor != "" || json.Unmarshal(resp.Data, &reply) != nil || reply.Mark == "" {
		return reply, false
	}
	return reply, true
}
