package main

import (
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

type toolCall struct{ requestID, callID, name, args string }
type owner struct{ auth, account, model string }

func (c client) owner(r request) owner { return owner{r.AuthID, c.auth.Account, r.Model} }

type session struct {
	owner        owner
	thread, turn string
	expires      time.Time
	calls        []toolCall
	answered     map[string]bool
}

var sessions = struct {
	sync.Mutex
	entries map[string]session
}{entries: make(map[string]session)}

func remember(id string, s session) {
	sessions.Lock()
	defer sessions.Unlock()
	now := time.Now()
	s.expires = now.Add(10 * time.Minute)
	for k, v := range sessions.entries {
		if !now.Before(v.expires) {
			delete(sessions.entries, k)
		}
	}
	sessions.entries[id] = s
}

func claim(who owner, prev string, outputs map[string]string) (session, error) {
	sessions.Lock()
	defer sessions.Unlock()
	for id, s := range sessions.entries {
		if who != s.owner || prev != "" && id != prev || len(s.calls) != len(outputs) || !time.Now().Before(s.expires) {
			continue
		}
		match := true
		for _, tc := range s.calls {
			if _, ok := outputs[tc.callID]; !ok {
				match = false
				break
			}
		}
		if match {
			delete(sessions.entries, id)
			return s, nil
		}
	}
	return session{}, invalid("no matching active Dot session or incomplete tool results")
}

func trailingResults(raw []byte) (map[string]string, error) {
	out := map[string]string{}
	input := ojson.GetBytes(raw, "input")
	if !input.IsArray() {
		return out, nil
	}
	items := input.Array()
	for i := len(items) - 1; i >= 0; i-- {
		v := items[i]
		if v.Get("type").String() != "function_call_output" {
			break
		}
		key := v.Get("call_id").String()
		if _, dup := out[key]; key == "" || dup {
			return nil, invalid("invalid or duplicate tool result")
		}
		p := v.Get("output")
		if p.IsArray() {
			var parts []string
			for _, item := range p.Array() {
				parts = append(parts, item.Get("text").String())
			}
			out[key] = strings.Join(parts, "\n")
		} else {
			out[key] = p.String()
		}
	}
	return out, nil
}

func (c client) resumeTools(s session, outputs map[string]string) (*turn, error) {
	stream, err := c.attach(s.thread)
	if err != nil {
		return nil, err
	}
	seen := s.answered
	if seen == nil {
		seen = map[string]bool{}
	}
	for _, tc := range s.calls {
		items := []obj{{"inputText": obj{"text": outputs[tc.callID]}}}
		reply := obj{"contentItems": obj{"values": items}, "success": true}
		_, err = c.rpc("ThreadService/RespondServerRequest", obj{"threadId": s.thread, "requestId": tc.requestID, "result": obj{"dynamicToolCallResponse": reply}})
		if err != nil {
			stream.close()
			return nil, err
		}
		seen[tc.requestID] = true
	}
	return &turn{thread: s.thread, id: s.turn, stream: stream, answered: seen}, nil
}

func parseCall(raw []byte) (toolCall, error) {
	v := ojson.ParseBytes(raw)
	id := v.Get("id")
	if id.IsObject() {
		if id.Get("string").String() != "" {
			id = id.Get("string")
		} else {
			id = id.Get("integer")
		}
	}
	name := v.Get("params.tool").String()
	args := v.Get("params.arguments").String()
	if args == "" {
		args = "{}"
	}
	if name == "" || id.String() == "" || !json.Valid([]byte(args)) {
		return toolCall{}, pluginabi.NewError("bad_tool", "invalid upstream tool request", 502)
	}
	return toolCall{id.String(), "call_" + uuid(), name, args}, nil
}

func (tc toolCall) emit(index int, send func(string, obj) error) (obj, error) {
	id := "fc_" + uuid()
	item := obj{"type": "function_call", "id": id, "call_id": tc.callID, "name": tc.name, "arguments": "", "status": "in_progress"}
	if err := send("response.output_item.added", obj{"output_index": index, "item": item}); err != nil {
		return nil, err
	}
	if err := send("response.function_call_arguments.delta", obj{"output_index": index, "item_id": id, "delta": tc.args}); err != nil {
		return nil, err
	}
	if err := send("response.function_call_arguments.done", obj{"output_index": index, "item_id": id, "arguments": tc.args}); err != nil {
		return nil, err
	}
	item["arguments"] = tc.args
	item["status"] = "completed"
	return item, send("response.output_item.done", obj{"output_index": index, "item": item})
}
