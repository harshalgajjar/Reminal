// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 Harshal Gajjar

package client

import (
	"encoding/json"

	"reminal/internal/protocol"
)

// pushReq is a phone-alert request riding dir_query. It needs no message type
// of its own: dir_query is already reserved to the machine channel, which
// answers only enrolled owners, so the request is owner-only by construction.
//
// The proof on top identifies WHICH owner device asked — every owner shares
// the channel key, so the channel alone cannot say — which is what lets a
// removed owner's phone go quiet. It is bound to the op and the endpoint, so
// a proof for "read my rules" cannot be replayed as "unsubscribe".
type pushReq struct {
	Op    string     `json:"op"` // get | set | remove | test | token
	Sub   pushSub    `json:"sub"`
	Rules *pushRules `json:"rules,omitempty"`
	Proof ownerProof `json:"proof"`
	// Token (op "token"): the one the relay sent this phone for this
	// machine, handed on by its page.
	Token string `json:"token,omitempty"`
	// ReqID is echoed back so the page can tell ITS answer from the answers
	// to other viewers' queries, which every viewer on the channel receives.
	ReqID string `json:"req_id,omitempty"`
}

// pushAction is what the owner device signs for one request: its op and the
// phone's endpoint, and for op "token" the token itself, so a proof for one
// token cannot be spent handing this machine another.
func pushAction(op, endpoint, token string) string {
	if op == "token" {
		return "push:token:" + endpoint + ":" + token
	}
	return "push:" + op + ":" + endpoint
}

// applyLocalPush answers one phone-alert request on this machine.
func (a *Agent) applyLocalPush(resp *protocol.DirResponse, q *pushReq) {
	out := &protocol.DirPush{ReqID: q.ReqID, Tokens: true}
	resp.Push = out
	if err := validPushSub(q.Sub); err != nil {
		out.Error = err.Error()
		return
	}
	if why := a.verifyOwnerAction(q.Proof, pushAction(q.Op, q.Sub.Endpoint, q.Token)); why != "" {
		out.Error = why
		return
	}
	switch q.Op {
	case "set":
		rules := defaultPushRules()
		if q.Rules != nil {
			rules = *q.Rules
		}
		rules = rules.clamp()
		if err := upsertPushSub(q.Proof.DevicePub, q.Sub, rules); err != nil {
			out.Error = "could not save: " + err.Error()
			return
		}
	case "remove":
		if err := removePushSub(q.Sub.Endpoint); err != nil {
			out.Error = "could not save: " + err.Error()
			return
		}
	case "token":
		if err := setPushToken(q.Sub.Endpoint, q.Token); err != nil {
			out.Error = err.Error()
			return
		}
	case "test":
		// Synchronous, so the page can say "sent" or say why not — the whole
		// point of the button is finding out whether the path works. As the
		// watcher sends: with the phone's token, if it has one here.
		e, ok := findPushSub(q.Sub.Endpoint)
		if !ok {
			e = pushEntry{Sub: q.Sub}
		}
		err := sendBound(e, pushMessage{
			Title: pushHostLabel(),
			Body:  "Test alert — this machine can reach this device.",
			Tag:   "test", URL: machinePushURL(),
		})
		if err != nil {
			out.Error = err.Error()
		} else {
			out.TestSent = true
		}
	case "get":
	default:
		out.Error = "unknown request"
		return
	}
	if e, ok := findPushSub(q.Sub.Endpoint); ok {
		out.Subscribed = true
		out.Tokened = e.Token != "" || e.NewToken != ""
		out.Rules, _ = json.Marshal(e.Rules)
	} else {
		out.Rules, _ = json.Marshal(defaultPushRules())
	}
}
