package main

import (
	"errors"
	"io"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2/pb"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func execute(h wire.HostClient, r request) (*wire.Result, error) {
	if upstreamModel(r.Model) == "" {
		return nil, invalid("unknown Dot model")
	}
	if strings.Contains(r.Alt, "compact") {
		return nil, pluginabi.NewError(pluginabi.ErrorCodeNotImplemented, "Dot compaction unavailable", 501)
	}
	c, err := connect(h, &r)
	if err != nil {
		return nil, err
	}

	t, err := c.start(r)
	if err != nil {
		return nil, err
	}
	if !r.Stream {
		payload, err := t.run(r)
		if err != nil {
			return nil, err
		}
		return &wire.Result{Data: pluginapi.ExecutorResponse{Payload: payload}}, nil
	}
	return async(h, r.StreamID, func() error { _, err := t.run(r); return err }), nil
}

func async(h wire.HostClient, id string, run func() error) *wire.Result {
	go func() {
		err := run()
		closeReq := obj{"stream_id": id}
		if err != nil {
			var detail *pluginabi.Error
			if !errors.As(err, &detail) {
				detail = pluginabi.NewError(pluginabi.ErrorCodeStreamTruncated, "Dot stream interrupted", 502)
			}
			closeReq["error_detail"] = detail
		}
		_ = h.Do("host.stream.close", closeReq, nil, true)
	}()
	return &wire.Result{Mode: pb.StreamMode_ASYNC}
}

// Interrupt only an admitted turn whose downstream request was canceled.
func (t *turn) interruptIfCanceled() {
	c := t.stream.c
	var state pluginapi.HostContextDoneResponse
	if c.callback == "" || t.id == "" || c.h.Do("host.context.done", pluginapi.HostContextDoneRequest{HostCallbackID: c.callback}, &state, false) != nil || !state.Done {
		return
	}
	// The canceled request context cannot carry its own cleanup RPC.
	c.callback = ""
	_, _ = c.rpc("ThreadService/InterruptTurn", obj{"threadId": t.thread, "turnId": t.id})
}

func (t *turn) run(r request) (payload []byte, runErr error) {
	active := true
	defer func() {
		t.stream.close()
		if runErr != nil && active {
			t.interruptIfCanceled()
		}
	}()
	id := "resp_" + uuid()
	resp := obj{"id": id, "model": r.Model, "object": "response", "created_at": time.Now().Unix(), "status": "in_progress", "output": []obj{}}
	seq := 0
	emit := func(kind string, data obj) error {
		if !r.Stream {
			return nil
		}
		data["type"] = kind
		data["sequence_number"] = seq
		seq++
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		return t.stream.c.h.Do("host.stream.emit", obj{"stream_id": r.StreamID, "payload": []byte("data: " + string(raw) + "\n\n")}, nil, seq == 1)
	}
	if err := emit("response.created", obj{"response": resp}); err != nil {
		return nil, err
	}
	msg := obj{"type": "message", "id": "msg_" + uuid(), "role": "assistant", "content": []obj{}, "status": "in_progress"}
	var output []obj
	var text, summary strings.Builder
	var reasoning obj
	finishSummary := func() error {
		if reasoning == nil {
			return nil
		}
		index := len(output)
		reasoning["summary"] = []obj{{"type": "summary_text", "text": summary.String()}}
		reasoning["status"] = "completed"
		if err := emit("response.reasoning_summary_text.done", obj{"output_index": index, "summary_index": 0, "item_id": reasoning["id"], "text": summary.String()}); err != nil {
			return err
		}
		item := reasoning
		output = append(output, item)
		reasoning = nil
		summary.Reset()
		return emit("response.output_item.done", obj{"item": item, "output_index": index})
	}
	var calls []toolCall
	seen := map[string]bool{}
	for {
		var line []byte
		var err error
		if len(calls) > 0 {
			line, err = t.stream.nextToolFrame()
			if errors.Is(err, io.EOF) {
				break
			}
		} else {
			line, err = t.stream.next()
		}
		if err != nil {
			return nil, pluginabi.NewError(pluginabi.ErrorCodeStreamTruncated, "ASB stream ended before completion", 502)
		}
		env := ojson.ParseBytes(line)
		if !env.IsObject() {
			return nil, pluginabi.NewError("bad_frame", "invalid ASB frame", 502)
		}
		if e := env.Get("error"); e.Exists() {
			if err := upstreamError(200, nil, []byte(e.Raw)); err != nil {
				return nil, err
			}
			return nil, pluginabi.NewError("rpc_error", "ASB rejected turn", 502)
		}
		if tc := env.Get("result.serverRequest.itemToolCall"); tc.Exists() {
			if tid := tc.Get("params.turnId").String(); t.id != "" && tid != "" && tid != t.id {
				continue
			}
			call, err := parseCall([]byte(tc.Raw))
			if err != nil {
				return nil, err
			}
			if !seen[call.requestID] && !t.answered[call.requestID] {
				seen[call.requestID] = true
				calls = append(calls, call)
			}
			continue
		}
		n := env.Get("result.notification")
		if problem := n.Get("error.params"); problem.Exists() {
			if tid := problem.Get("turnId").String(); tid != "" && t.id != "" && tid != t.id {
				continue
			}
			return nil, turnError(problem.Raw)
		}
		if v := n.Get("itemReasoningSummaryTextDelta.params"); v.Exists() && text.Len() == 0 {
			if tid := v.Get("turnId").String(); tid != "" && t.id != "" && tid != t.id {
				continue
			}
			if reasoning == nil {
				reasoning = obj{"type": "reasoning", "id": "rs_" + uuid(), "summary": []obj{}}
				if err := emit("response.output_item.added", obj{"item": reasoning, "output_index": len(output)}); err != nil {
					return nil, err
				}
			}
			d := v.Get("delta").String()
			summary.WriteString(d)
			if err := emit("response.reasoning_summary_text.delta", obj{"delta": d, "item_id": reasoning["id"], "summary_index": 0, "output_index": len(output)}); err != nil {
				return nil, err
			}
			continue
		}
		message := n.Get("itemAgentMessageDelta.params")
		finalOnly := false
		if !message.Exists() && text.Len() == 0 {
			message = n.Get("itemCompleted.params")
			finalOnly = true
		}
		if v := message; v.Exists() {
			if tid := v.Get("turnId").String(); t.id != "" && tid != "" && tid != t.id {
				continue
			}
			d := v.Get("delta").String()
			if finalOnly {
				d = v.Get("item.agentMessage.text").String()
			}
			if d == "" {
				continue
			}
			if text.Len() == 0 {
				if err := finishSummary(); err != nil {
					return nil, err
				}
				if err := emit("response.output_item.added", obj{"output_index": len(output), "item": msg}); err != nil {
					return nil, err
				}
			}
			text.WriteString(d)
			if err := emit("response.output_text.delta", obj{"output_index": len(output), "content_index": 0, "item_id": msg["id"], "delta": d}); err != nil {
				return nil, err
			}
		}
		if usage := n.Get("threadTokenUsageUpdated.params"); usage.Exists() {
			if tid := usage.Get("turnId").String(); tid != "" && tid != t.id {
				continue
			}
			u := usage.Get("tokenUsage.last")
			if !u.Exists() {
				continue
			}
			resp["usage"] = obj{"input_tokens": u.Get("inputTokens").Int(), "output_tokens": u.Get("outputTokens").Int(), "total_tokens": u.Get("totalTokens").Int(), "input_tokens_details": obj{"cached_tokens": u.Get("cachedInputTokens").Int()}, "output_tokens_details": obj{"reasoning_tokens": u.Get("reasoningOutputTokens").Int()}}
		}
		v := n.Get("turnCompleted.params.turn")
		if !v.Exists() {
			continue
		}
		if tid := v.Get("id").String(); t.id != "" && tid != "" && tid != t.id {
			continue
		}
		active = false
		if v.Get("error.message").String() != "" || v.Get("status").String() != "TURN_STATUS_COMPLETED" {
			return nil, turnError(v.Get("error").Raw)
		}
		break
	}
	if err := finishSummary(); err != nil {
		return nil, err
	}
	if text.Len() == 0 && len(calls) == 0 {
		return nil, pluginabi.NewError(pluginabi.ErrorCodeStreamTruncated, "Dot completed without text or tool calls", 502)
	}
	if text.Len() > 0 {
		msg["content"] = []obj{{"type": "output_text", "text": text.String(), "annotations": []any{}}}
		msg["status"] = "completed"
		output = append(output, msg)
		if err := emit("response.output_item.done", obj{"item": msg, "output_index": len(output) - 1}); err != nil {
			return nil, err
		}
	}
	for _, tc := range calls {
		item, err := tc.emit(len(output), emit)
		if err != nil {
			return nil, err
		}
		output = append(output, item)
	}
	resp["output"] = output
	resp["status"] = "completed"
	for i := range calls {
		calls[i].args = ""
		calls[i].name = ""
	}
	remember(id, session{owner: t.stream.c.owner(r), thread: t.thread, turn: t.id, calls: calls, answered: t.answered})
	completed := obj{"type": "response.completed", "response": resp}
	if r.Stream {
		return nil, emit("response.completed", completed)
	}
	if r.Format == "codex" {
		return json.Marshal(completed)
	}
	return json.Marshal(resp)
}
