package main

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const rpcPrefix = "/oaiproto.codex_app_server_backend."

type client struct {
	h        wire.HostClient
	callback string
	auth     credential
}

func (c client) post(url string, body any, accept string) (wire.HTTPRequest, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return wire.HTTPRequest{}, err
	}
	return wire.HTTPRequest{HostCallbackID: c.callback, Method: "POST", URL: url, Headers: c.headers(accept), Body: raw}, nil
}

func (c client) headers(accept string) http.Header {
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", accept)
	headers.Set("Authorization", "Bearer "+c.auth.Token)
	headers.Set("ChatGPT-Account-Id", c.auth.Account)
	headers.Set("X-OpenAI-Product-Sku", "codex")
	headers.Set("Originator", "Codex Desktop")
	headers.Set("User-Agent", "Codex Desktop/26.1201.41126 (Windows; x86_64)")
	return headers
}

func rpcBody(method string, request any) map[string]any {
	return map[string]any{"method": rpcPrefix + method, "request": request}
}

func (c client) rpc(method string, request any) ([]byte, error) {
	return c.send(grpcURL, rpcBody(method, request))
}

func (c client) send(url string, body any) ([]byte, error) {
	req, err := c.post(url, body, "application/json")
	if err != nil {
		return nil, err
	}
	return c.do(req)
}

func (c client) do(req wire.HTTPRequest) ([]byte, error) {
	var res pluginapi.HTTPResponse
	if err := c.h.Do("host.http.do", req, &res, false); err != nil {
		return nil, err
	}
	if err := upstreamError(res.StatusCode, res.Headers, res.Body); err != nil {
		return nil, err
	}
	return res.Body, nil
}

func turnError(raw string) error {
	if err := upstreamError(200, nil, []byte(raw)); err != nil {
		return err
	}
	return pluginabi.NewError("turn_failed", "Dot turn did not complete", 502)
}

func upstreamError(status int, headers http.Header, body []byte) error {
	detail := ojson.ParseBytes(body)
	if nested := detail.Get("error"); nested.IsObject() {
		detail = nested
	}
	info := strings.ToLower(detail.Get("codexErrorInfo").String())
	msg := strings.ToLower(detail.Get("message").String())
	if info == "contextwindowexceeded" || detail.Get("code").String() == "context_length_exceeded" || strings.Contains(msg, "ran out of room in the model's context window") {
		return invalid("context_length_exceeded: input exceeds the model context window")
	}
	switch info {
	case "ratelimitexceeded", "rate_limit_exceeded", "usagelimitexceeded", "usage_limit_exceeded":
		status = 429
	}
	code := ojson.GetBytes(body, "code").String()
	if code == "" {
		code = ojson.GetBytes(body, "error.code").String()
	}
	if status >= 200 && status < 300 {
		switch strings.ToUpper(code) {
		case "", "OK", "0":
			return nil
		case "3", "INVALID_ARGUMENT":
			status = 400
		case "5", "NOT_FOUND":
			status = 404
		case "7", "PERMISSION_DENIED":
			status = 403
		case "8", "RESOURCE_EXHAUSTED", "RATE_LIMIT_EXCEEDED", "USAGE_LIMIT_EXCEEDED":
			status = 429
		case "14", "UNAVAILABLE":
			status = 503
		case "16", "UNAUTHENTICATED":
			status = 401
		default:
			status = 502
		}
	}
	if status < 400 || status > 599 {
		status = 502
	}
	e := pluginabi.NewError("dot_upstream", "Dot upstream: "+http.StatusText(status), status)
	if status == 400 || status == 413 {
		e.Code = pluginabi.ErrorCodeRequestScoped
	}
	if status == 429 && (info == "usagelimitexceeded" || info == "usage_limit_exceeded" || code == "usage_limit_exceeded") {
		e.Code = pluginabi.ErrorCodeCredentialQuota
		e.CredentialScoped = true
	}
	if status == 401 {
		e.CredentialScoped = true
	}
	if seconds, err := strconv.Atoi(headers.Get("Retry-After")); err == nil && seconds > 0 {
		e.RetryAfterSeconds = seconds
	}
	return e
}
