package main

import (
	"crypto/rand"
	"fmt"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

type obj = map[string]any
type turn struct {
	thread, id string
	stream     *attachment
	answered   map[string]bool
}

func invalid(message string) error {
	return pluginabi.NewError(pluginabi.ErrorCodeRequestScoped, message, 400)
}

func uuid() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// ASB accepts a single user turn, not a list of role-tagged messages.
func conversation(raw []byte, chained bool) ([]obj, string) {
	p := ojson.ParseBytes(raw)
	instructions := p.Get("instructions").String()
	input := p.Get("input")
	type message struct {
		role, text string
		images     []obj
	}
	var messages []message
	if !input.IsArray() {
		if input.String() != "" {
			messages = append(messages, message{role: "User", text: input.String()})
		}
	} else {
		for _, v := range input.Array() {
			role := v.Get("role").String()
			m := message{role: "User"}
			content := v.Get("content")
			switch v.Get("type").String() {
			case "function_call_output":
				m.role = "Tool"
				m.text = v.Get("output").String()
			case "function_call":
				m.role = "Assistant"
				m.text = v.Get("name").String() + "(" + v.Get("arguments").String() + ")"
			case "reasoning":
				continue
			default:
				if content.IsArray() {
					var parts []string
					for _, part := range content.Array() {
						if u := part.Get("image_url").String(); u != "" {
							m.images = append(m.images, obj{"image": obj{"image": obj{"url": u}}})
						}
						if text := part.Get("text").String(); text != "" {
							parts = append(parts, text)
						}
					}
					m.text = strings.Join(parts, "\n")
				} else {
					m.text = content.String()
				}
				switch role {
				case "developer", "system":
					if instructions != "" {
						instructions += "\n"
					}
					instructions += m.text
					continue
				case "assistant":
					m.role = "Assistant"
				case "tool":
					m.role = "Tool"
				}
			}
			if chained && m.role == "Assistant" {
				messages = nil
				continue
			}
			if m.text != "" || len(m.images) > 0 {
				messages = append(messages, m)
			}
		}
	}
	history := false
	for _, m := range messages {
		if m.role != "User" {
			history = true
			break
		}
	}
	var lines []string
	var images []obj
	for i, m := range messages {
		if m.text != "" {
			if history {
				m.text = m.role + ":\n" + m.text
			}
			lines = append(lines, m.text)
		}
		if !history || i == len(messages)-1 {
			images = append(images, m.images...)
		}
	}
	var items []obj
	if len(lines) > 0 {
		items = append(items, obj{"text": obj{"text": strings.Join(lines, "\n\n")}})
	}
	return append(items, images...), instructions
}

func (c client) start(r request) (*turn, error) {
	p := ojson.ParseBytes(r.Payload)
	outputs, err := trailingResults(r.Payload)
	if err != nil {
		return nil, err
	}
	previous := p.Get("previous_response_id").String()
	var thread string
	if previous != "" || len(outputs) > 0 {
		s, err := claim(c.owner(r), previous, outputs)
		if err != nil {
			return nil, err
		}
		if len(outputs) > 0 {
			return c.resumeTools(s, outputs)
		}
		thread = s.thread
	}
	model := upstreamModel(r.Model)
	effort := p.Get("reasoning.effort").String()
	if effort == "" {
		effort = "medium"
	}
	if model != "gpt-6.3-astra" && (effort == "persistent" || effort == "ultra") {
		effort = "max"
	}
	pre := obj{"model": model, "threadSource": "aeon_child", "ephemeral": true, "deferredEnvironment": true, "enableTokenUsageProjection": true, "config": obj{"features": obj{"flags": obj{"apps": false}}}}
	messageID := uuid()
	add := obj{"clientUserMessageId": messageID, "model": model, "effort": effort}
	if summary := p.Get("reasoning.summary").String(); summary != "" && summary != "none" {
		add["summary"] = obj{"string": "REASONING_SUMMARY_STRING_AUTO"}
	}
	tier := p.Get("service_tier").String()
	if tier == "priority" {
		tier = "fast"
	}
	switch tier {
	case "fast", "flex", "ultrafast":
		pre["serviceTier"] = obj{"string": tier}
		add["serviceTier"] = pre["serviceTier"]
	}
	var tools []obj
	for _, v := range p.Get("tools").Array() {
		if v.Get("type").String() != "function" {
			continue
		}
		schema := v.Get("parameters").Raw
		if schema == "" {
			schema = `{"type":"object","properties":{}}`
		}
		tools = append(tools, obj{"function": obj{"name": v.Get("name").String(), "description": v.Get("description").String(), "inputSchema": json.RawMessage(schema)}})
	}
	if len(tools) > 0 {
		pre["dynamicTools"] = obj{"values": tools}
	}
	items, instructions := conversation(r.Payload, thread != "")
	if len(items) == 0 {
		return nil, invalid("missing input")
	}
	if instructions != "" {
		if thread == "" {
			pre["developerInstructions"] = instructions
		} else {
			add["developerInstructions"] = instructions
		}
	}
	add["input"] = obj{"values": items}
	if thread == "" {
		raw, err := c.rpc("ThreadService/Prewarm", pre)
		if err != nil {
			return nil, err
		}
		thread = ojson.GetBytes(raw, "thread.id").String()
		if thread == "" {
			return nil, pluginabi.NewError("invalid_thread", "missing thread id", 502)
		}
	}
	s, err := c.attach(thread)
	if err != nil {
		return nil, err
	}
	add["threadId"] = thread
	raw, err := c.rpc("ThreadService/AddUserMessage", add)
	if err != nil {
		s.close()
		return nil, err
	}
	id, err := admittedTurn(raw, messageID)
	if err != nil {
		s.close()
		return nil, err
	}
	return &turn{thread: thread, id: id, stream: s}, nil
}

// A live Attach may also carry other turns. Never follow an ambiguous receipt.
func admittedTurn(raw []byte, messageID string) (string, error) {
	p := ojson.ParseBytes(raw)
	echo := p.Get("clientUserMessageId")
	if !json.Valid(raw) || (echo.Exists() && (echo.Type != ojson.String || echo.String() != messageID)) {
		return "", pluginabi.NewError("wrong_receipt", "Dot message receipt mismatch", 502)
	}
	outcome := p.Get("admissionOutcome")
	if outcome.Exists() {
		switch strings.TrimPrefix(outcome.String(), "ADD_USER_MESSAGE_RESPONSE_ADMISSION_OUTCOME_") {
		case "STARTED", "STEERED", "1", "2":
		case "DUPLICATE", "3":
			return "", pluginabi.NewError(pluginabi.ErrorCodeRequestScoped, "Dot message already submitted", 409)
		case "QUEUED", "4":
			return "", pluginabi.NewError(pluginabi.ErrorCodeRequestScoped, "Dot message queued; no active turn to follow", 409)
		default:
			return "", pluginabi.NewError("unknown_receipt", "Unknown Dot message outcome", 502)
		}
	}
	id := p.Get("turn.id")
	if id.Type != ojson.String || strings.TrimSpace(id.String()) == "" {
		return "", pluginabi.NewError("missing_turn", "Dot did not return a turn ID", 502)
	}
	return id.String(), nil
}
