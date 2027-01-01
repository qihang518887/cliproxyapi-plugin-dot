package test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/pluginhost"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers/claude"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers/openai"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	_ "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin"
)

// Load the unmodified local DLL without registering any credentials or making requests.
func TestDotBinary(t *testing.T) {
	dir := filepath.Join(os.Getenv("DOT_TEST_DIR"), "binary")
	ctx := context.Background()
	h := pluginhost.New()
	defer h.ShutdownAllContext(ctx)
	yes := true
	h.ApplyConfig(ctx, &config.Config{AuthDir: t.TempDir(), Plugins: config.PluginsConfig{Enabled: true, Dir: dir, Configs: map[string]config.PluginInstanceConfig{"codex-aeon": {Enabled: &yes}}}})
	if !h.PluginLoaded("codex-aeon") || h.HasAuthProvider("codex-aeon") {
		t.Fatal("production DLL registration failed")
	}
	mgr := coreauth.NewManager(nil, nil, nil)
	h.RegisterModels(ctx, registry.GetGlobalRegistry())
	h.RegisterExecutors(mgr, registry.GetGlobalRegistry())
	if _, ok := mgr.Executor("codex-aeon"); !ok {
		t.Fatal("missing executor")
	}
}

type dotOriginalCodex struct{ coreauth.ProviderExecutor }

func (dotOriginalCodex) Identifier() string { return "codex" }
func (dotOriginalCodex) Execute(_ context.Context, a *coreauth.Auth, r cliproxyexecutor.Request, _ cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	return cliproxyexecutor.Response{Payload: []byte(`{"id":"original-codex","object":"response","output":[]}`)}, nil
}

func TestDotFormats(t *testing.T) {
	ctx := context.Background()
	var attaches, answers, prewarms atomic.Int32
	var wantEffort, token atomic.Value
	token.Store("test-only")
	wantEffort.Store("")
	released := make(chan struct{}, 1)
	interrupted := make(chan struct{}, 1)
	var submits, interrupts atomic.Int32
	var cliActive atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token.Load().(string) || r.Header.Get("ChatGPT-Account-Id") != "fixture" {
			t.Error("bad auth headers")
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/models" {
			io.WriteString(w, `{"models":[{"slug":"gpt-6.3-astra","supported_reasoning_levels":[{"effort":"medium"},{"effort":"ultra"},{"effort":"persistent"}]},{"slug":"future","visibility":"hide","supported_reasoning_levels":[{"effort":"ultra"}]}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)

		switch ojson.GetBytes(b, "method").String() {
		case "/oaiproto.codex_app_server_backend.ThreadService/Prewarm":
			prewarms.Add(1)
			if id := ojson.GetBytes(b, "request.model").String(); id != "gpt-6.3-astra" && id != "future" {
				t.Error("unmapped upstream model", id)
			}
			switch mode := ojson.GetBytes(b, "request.developerInstructions").String(); mode {
			case "unauthorized":
				w.WriteHeader(401)
				return
			case "limited":
				w.Header().Set("Retry-After", "42")
				w.WriteHeader(429)
				return
			case "cancel", "bad-echo", "queued", "duplicate", "overflow", "truncated", "final-only":
				fmt.Fprintf(w, `{"thread":{"id":%q}}`, mode)
				return
			}
			if !cliActive.Load() && (ojson.GetBytes(b, "request.dynamicTools.values.0.function.name").String() != "probe_tool" || ojson.GetBytes(b, "request.serviceTier.string").String() != "ultrafast") {
				t.Error("tool/tier not preserved")
			}
			if ojson.GetBytes(b, "request.developerInstructions").String() == "summary" {
				io.WriteString(w, `{"thread":{"id":"summary"}}`)
				return
			}
			if ojson.GetBytes(b, "request.developerInstructions").String() == "parallel" || ojson.GetBytes(b, "request.dynamicTools.values.0.function.description").String() == "parallel" {
				io.WriteString(w, `{"thread":{"id":"parallel"}}`)
				return
			}
			io.WriteString(w, `{"thread":{"id":"test"}}`)
			return
		case "/oaiproto.codex_app_server_backend.ThreadService/Attach":
			w.Header().Set("Content-Type", "application/x-ndjson")
			switch ojson.GetBytes(b, "request.threadId").String() {
			case "cancel":
				fmt.Fprintln(w, `{"result":{"notification":{"itemAgentMessageDelta":{"params":{"delta":"started"}}}}}`)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				released <- struct{}{}
				return
			case "overflow":
				fmt.Fprintln(w, `{"result":{"notification":{"turnCompleted":{"params":{"turn":{"id":"turn","status":"TURN_STATUS_FAILED","error":{"codexErrorInfo":"contextWindowExceeded","message":"input too long"}}}}}}}`)
				return
			case "final-only":
				fmt.Fprintln(w, `{"result":{"notification":{"itemAgentMessageDelta":{"params":{"turnId":"stale","delta":"stale-text"}}}}}`)
				fmt.Fprintln(w, `{"result":{"notification":{"threadTokenUsageUpdated":{"params":{"turnId":"turn","tokenUsage":{"last":{"totalTokens":123}}}}}}}`)
				fmt.Fprintln(w, `{"result":{"notification":{"threadTokenUsageUpdated":{"params":{"turnId":"stale","tokenUsage":{"last":{"totalTokens":99999}}}}}}}`)
				fmt.Fprintln(w, `{"result":{"notification":{"itemCompleted":{"params":{"turnId":"turn","item":{"agentMessage":{"text":"non-delta reply"}}}}}}}`)
				fmt.Fprintln(w, `{"result":{"notification":{"turnCompleted":{"params":{"turn":{"id":"turn","status":"TURN_STATUS_COMPLETED"}}}}}}`)
				return
			case "truncated":
				fmt.Fprintln(w, `{"result":{}}`)
				return
			}
			if ojson.GetBytes(b, "request.threadId").String() == "summary" {
				fmt.Fprintln(w, `{"result":{"notification":{"itemReasoningSummaryTextDelta":{"params":{"turnId":"turn","delta":"sample-summary"}}}}}`)
			}
			if ojson.GetBytes(b, "request.threadId").String() == "parallel" && attaches.Add(1) == 1 {
				for _, i := range []int{1, 2, 2} {
					fmt.Fprintf(w, `{"result":{"serverRequest":{"itemToolCall":{"id":{"integer":%d},"params":{"turnId":"turn","tool":"probe_tool","arguments":{"x":%d}}}}}}`+"\n", i, i)
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
				return
			}
			io.WriteString(w, `{"result":{"notification":{"itemAgentMessageDelta":{"params":{"delta":"pong"}}}}}`+"\n"+`{"result":{"notification":{"turnCompleted":{"params":{"turn":{"id":"turn","status":"TURN_STATUS_COMPLETED"}}}}}}`+"\n")
			return
		case "/oaiproto.codex_app_server_backend.ThreadService/RespondServerRequest":
			id := ojson.GetBytes(b, "request.requestId").String()
			if ojson.GetBytes(b, "request.threadId").String() != "parallel" || ojson.GetBytes(b, "request.result.dynamicToolCallResponse.contentItems.values.0.inputText.text").String() != "answer"+id {
				t.Error("tool mismatch")
			}
			answers.Add(1)
			io.WriteString(w, `{}`)
			return
		case "/oaiproto.codex_app_server_backend.ThreadService/InterruptTurn":
			interrupts.Add(1)
			if ojson.GetBytes(b, "request.threadId").String() != "cancel" || ojson.GetBytes(b, "request.turnId").String() != "turn" {
				t.Error("wrong interrupt target")
			}
			select {
			case interrupted <- struct{}{}:
			default:
				t.Error("duplicate interrupt")
			}
			io.WriteString(w, `{}`)
			return
		case "/oaiproto.codex_app_server_backend.ThreadService/AddUserMessage":
			submits.Add(1)
			if want := wantEffort.Load().(string); want != "" && ojson.GetBytes(b, "request.effort").String() != want {
				t.Errorf("effort got %s, want %s", ojson.GetBytes(b, "request.effort").String(), want)
			}
			if ojson.GetBytes(b, "request.threadId").String() == "summary" && (ojson.GetBytes(b, "request.effort").String() != "persistent" || ojson.GetBytes(b, "request.summary.string").String() != "REASONING_SUMMARY_STRING_AUTO") {
				t.Error("lost reasoning options")
			}
			if cliActive.Load() {
				if !strings.Contains(ojson.GetBytes(b, "request.input.values").Raw, "dot-offline-check") {
					t.Error("missing CLI input")
				}
			} else if ojson.GetBytes(b, "request.input.values.0.text.text").String() != "ping" {
				t.Error("input not preserved")
			}
			echo := ojson.GetBytes(b, "request.clientUserMessageId").String()
			outcome := "STARTED"
			switch ojson.GetBytes(b, "request.threadId").String() {
			case "bad-echo":
				echo = "other"
			case "queued":
				outcome = "QUEUED"
			case "duplicate":
				outcome = "DUPLICATE"
			}
			fmt.Fprintf(w, `{"turn":{"id":"turn"},"clientUserMessageId":%q,"admissionOutcome":"ADD_USER_MESSAGE_RESPONSE_ADMISSION_OUTCOME_%s"}`, echo, outcome)
			return
		default:
			t.Error("unexpected RPC")
			w.WriteHeader(400)
		}
	}))
	defer srv.Close()
	testDir := os.Getenv("DOT_TEST_DIR")
	if testDir == "" {
		t.Fatal("DOT_TEST_DIR is required")
	}
	if err := os.WriteFile(filepath.Join(testDir, "mock-url"), []byte(srv.URL), 0600); err != nil {
		t.Fatal(err)
	}
	h := pluginhost.New()
	defer h.ShutdownAllContext(ctx)
	yes := true
	authDir := t.TempDir()
	mgr := coreauth.NewManager(nil, nil, nil)
	mgr.RegisterExecutor(dotOriginalCodex{})
	h.SetAuthManager(mgr)
	h.ApplyConfig(ctx, &config.Config{AuthDir: authDir, Plugins: config.PluginsConfig{Enabled: true, Dir: os.Getenv("DOT_TEST_DIR"), Configs: map[string]config.PluginInstanceConfig{"codex-aeon": {Enabled: &yes}}}})
	reg := registry.GetGlobalRegistry()
	if h.HasAuthProvider("codex-aeon") {
		t.Fatal("unexpected independent login")
	}
	path := filepath.Join(authDir, "codex.json")
	local := []byte(`{"type":"codex","account_id":"fixture","access_token":"test-only","refresh_token":"do-not-copy"}`)
	if err := os.WriteFile(path, local, 0600); err != nil {
		t.Fatal(err)
	}
	if _, owned, err := h.ParseAuth(ctx, pluginapi.AuthParseRequest{RawJSON: local, FileName: "codex.json"}); owned || err != nil {
		t.Fatal("foreign credential claimed")
	}
	a := &coreauth.Auth{ID: "codex.json", FileName: "codex.json", Provider: "codex", Status: coreauth.StatusActive, Attributes: map[string]string{"auth_kind": "oauth", "path": path}}
	if _, err := mgr.Register(ctx, a); err != nil {
		t.Fatal(err)
	}
	reg.RegisterClient(a.ID, "codex", []*registry.ModelInfo{{ID: "gpt-6.3-astra"}})
	defer reg.UnregisterClient(a.ID)
	h.RegisterModels(ctx, reg)
	h.RegisterExecutors(mgr, reg)
	mgr.RefreshSchedulerEntry(a.ID)
	base := handlers.NewBaseAPIHandlers(&sdkconfig.SDKConfig{}, mgr)
	base.SetPluginHost(h)
	oa := openai.NewOpenAIAPIHandler(base)
	router := gin.New()
	router.POST("/v1/chat/completions", oa.ChatCompletions)
	router.POST("/v1/messages", claude.NewClaudeCodeAPIHandler(base).ClaudeMessages)
	router.POST("/v1/responses", openai.NewOpenAIResponsesAPIHandler(base).Responses)
	router.POST("/v1/responses/compact", openai.NewOpenAIResponsesAPIHandler(base).Compact)
	post := func(path, body, want string) string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %.260s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const baseInput = `"model":"dot-gpt-6.3-astra","service_tier":"ultrafast","tools":[{"type":"function","name":"probe_tool","parameters":{"type":"object"}}]`
	t.Run("native-coexistence", func(t *testing.T) {
		if len(reg.GetModelProviders("dot-gpt-6.3-astra")) == 0 {
			t.Fatal("missing Dot catalog entry")
		}
		post("/v1/responses", `{"model":"gpt-6.3-astra","input":"local"}`, "original-codex")
		if prewarms.Load() != 0 {
			t.Fatal("native model hijacked")
		}
		wantEffort.Store("ultra")
		defer wantEffort.Store("")
		post("/v1/responses", `{`+strings.Replace(baseInput, "gpt-6.3-astra", "future", 1)+`,"reasoning":{"effort":"ultra"},"input":"ping"}`, "pong")
	})
	for _, stream := range []string{"true", "false"} {
		post("/v1/responses", `{`+baseInput+`,"instructions":"summary","input":"ping","reasoning":{"effort":"persistent","summary":"auto"},"stream":`+stream+`}`, "sample-summary")
	}
	first := post("/v1/responses", `{`+baseInput+`,"instructions":"parallel","input":"ping"}`, "function_call")
	calls := ojson.Get(first, "output").Array()
	if len(calls) != 2 {
		t.Fatalf("expected two parallel calls: %.200s", first)
	}
	second := post("/v1/responses", fmt.Sprintf(`{%s,"previous_response_id":%q,"input":[{"type":"function_call_output","call_id":%q,"output":"answer2"},{"type":"function_call_output","call_id":%q,"output":"answer1"}]}`, baseInput, ojson.Get(first, "id").String(), calls[1].Get("call_id").String(), calls[0].Get("call_id").String()), "pong")
	post("/v1/responses", fmt.Sprintf(`{%s,"previous_response_id":%q,"input":"ping"}`, baseInput, ojson.Get(second, "id").String()), "pong")
	if answers.Load() != 2 || attaches.Load() != 3 {
		t.Error("did not resume original thread", answers.Load(), attaches.Load())
	}
	for f, b := range map[string]string{
		"openai":          `{"model":"dot","stream":true,"service_tier":"ultrafast","messages":[{"role":"user","content":"ping"}],"tools":[{"type":"function","function":{"name":"probe_tool","parameters":{"type":"object"}}}]}`,
		"claude":          `{"model":"dot","stream":true,"service_tier":"ultrafast","messages":[{"role":"user","content":"ping"}],"tools":[{"name":"probe_tool","input_schema":{"type":"object"}}]}`,
		"openai-response": `{"model":"dot","stream":true,"service_tier":"ultrafast","input":"ping","tools":[{"type":"function","name":"probe_tool","parameters":{"type":"object"}}]}`,
	} {
		path := map[string]string{"openai": "/v1/chat/completions", "openai-response": "/v1/responses", "claude": "/v1/messages"}[f]
		body := strings.Replace(b, `"dot"`, `"dot-gpt-6.3-astra"`, 1)
		post(path, strings.Replace(body, `"stream":true`, `"stream":false`, 1), "pong")
		post(path, body, "pong")
	}

	for _, protocol := range []string{"chat", "claude"} {
		t.Run(protocol+"-tools", func(t *testing.T) {
			wantEffort.Store(map[string]string{"chat": "persistent", "claude": "ultra"}[protocol])
			defer wantEffort.Store("")
			attaches.Store(0)
			answers.Store(0)
			const shared = `"model":"dot-gpt-6.3-astra","service_tier":"ultrafast"`
			const prompt = `{"role":"user","content":"ping"}`
			path := "/v1/chat/completions"
			params := shared + `,"reasoning_effort":"persistent","tools":[{"type":"function","function":{"name":"probe_tool","description":"parallel","parameters":{"type":"object"}}}]`
			key := "choices.0.message.tool_calls"
			if protocol == "claude" {
				path = "/v1/messages"
				params = shared + `,"output_config":{"effort":"ultra"},"tools":[{"name":"probe_tool","description":"parallel","input_schema":{"type":"object"}}]`
				key = "content"
			}
			initial := post(path, `{`+params+`,"messages":[`+prompt+`]}`, "probe_tool")
			items := ojson.Get(initial, key)
			if len(items.Array()) != 2 {
				t.Fatalf("missing tools %.350s", initial)
			}
			one, two := items.Get("0.id").String(), items.Get("1.id").String()
			follow := fmt.Sprintf(`%s,{"role":"assistant","tool_calls":%s},{"role":"tool","tool_call_id":%q,"content":"answer2"},{"role":"tool","tool_call_id":%q,"content":"answer1"}`, prompt, items.Raw, two, one)
			if protocol == "claude" {
				follow = fmt.Sprintf(`%s,{"role":"assistant","content":%s},{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"answer2"},{"type":"tool_result","tool_use_id":%q,"content":"answer1"}]}`, prompt, items.Raw, two, one)
			}
			post(path, `{`+params+`,"messages":[`+follow+`]}`, "pong")
			if answers.Load() != 2 || attaches.Load() != 2 {
				t.Error("wrong tool routing", answers.Load(), attaches.Load())
			}
		})
	}
	makeReq := func(mode string) (cliproxyexecutor.Request, cliproxyexecutor.Options) {
		payload := []byte(`{` + baseInput + `,"input":"ping","instructions":"` + mode + `"}`)
		return cliproxyexecutor.Request{Model: "dot-gpt-6.3-astra", Format: "openai-response", Payload: payload}, cliproxyexecutor.Options{SourceFormat: "openai-response", ResponseFormat: "openai-response", OriginalRequest: payload}
	}
	finalOnly := post("/v1/responses", `{`+baseInput+`,"instructions":"final-only","input":"ping"}`, "non-delta reply")
	if strings.Contains(finalOnly, "stale-text") || ojson.Get(finalOnly, "usage.total_tokens").Int() != 123 {
		t.Error("stale turn leaked into result")
	}
	for _, mode := range []string{"bad-echo", "queued", "duplicate"} {
		t.Run(mode, func(t *testing.T) {
			before := submits.Load()
			req, opt := makeReq(mode)
			_, err := h.ExecutePluginExecutor(ctx, "codex-aeon", req, opt)
			if err == nil || submits.Load() != before+1 {
				t.Error("unconfirmed submission accepted or repeated")
			}
		})
	}
	t.Run("cancel", func(t *testing.T) {
		sc, cancel := context.WithCancel(ctx)
		defer cancel()
		req, opt := makeReq("cancel")
		opt.Stream = true
		stream, err := h.ExecutePluginExecutorStream(sc, "codex-aeon", req, opt)
		if err != nil {
			t.Fatal(err)
		}
		seen := false
		deadline := time.After(4 * time.Second)
		for {
			select {
			case ch, ok := <-stream.Chunks:
				if !ok {
					if !seen {
						t.Fatal("empty stream")
					}
					select {
					case <-released:
						select {
						case <-interrupted:
						case <-deadline:
							t.Fatal("missing upstream interrupt")
						}
					case <-deadline:
						t.Fatal("attachment still connected")
					}
					return
				}
				if strings.Contains(string(ch.Payload), "started") {
					seen = true
					cancel()
				}
			case <-deadline:
				t.Fatal("stream did not stop")
			}
		}
	})
	for _, mode := range []string{"overflow", "truncated", "unauthorized", "limited"} {
		t.Run(mode, func(t *testing.T) {
			req, opt := makeReq(mode)
			_, err := h.ExecutePluginExecutor(ctx, "codex-aeon", req, opt)
			expected := map[string]int{"overflow": 400, "truncated": 502, "unauthorized": 401, "limited": 429}[mode]
			s, ok := err.(interface{ StatusCode() int })
			if !ok || s.StatusCode() != expected {
				t.Errorf("expected %d, got %T %v", expected, err, err)
			}
		})
	}
	t.Run("stream-error", func(t *testing.T) {
		req, opt := makeReq("overflow")
		opt.Stream = true
		stream, err := h.ExecutePluginExecutorStream(ctx, "codex-aeon", req, opt)
		if err != nil {
			t.Fatal(err)
		}
		failed := false
		for chunk := range stream.Chunks {
			if strings.Contains(string(chunk.Payload), "response.completed") {
				t.Fatal("failure reported as success")
			}
			if chunk.Err != nil {
				failed = strings.Contains(chunk.Err.Error(), "context_length_exceeded")
			}
		}
		if !failed {
			t.Fatal("structured stream error lost")
		}
	})
	t.Run("request-scoped", func(t *testing.T) {
		req, opt := makeReq("overflow")
		_, err := h.ExecutePluginExecutor(ctx, "codex-aeon", req, opt)
		if err == nil || !strings.Contains(err.Error(), "context_length_exceeded") {
			t.Fatalf("overflow: %v", err)
		}
		account, _ := mgr.GetByID(a.ID)
		if st := account.ModelStates[req.Model]; account.Unavailable || st != nil && st.Unavailable {
			t.Fatal("cancellation or overflow penalized account")
		}
	})
	t.Run("compact", func(t *testing.T) {
		before := prewarms.Load()
		req, _ := makeReq("compact")
		w := httptest.NewRecorder()
		httpReq := httptest.NewRequest("POST", "/v1/responses/compact", bytes.NewReader(req.Payload))
		httpReq.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, httpReq)
		if w.Code < 400 || prewarms.Load() != before {
			t.Errorf("compact misrouted: %d", w.Code)
		}
	})

	t.Run("cli", func(t *testing.T) {
		binary := os.Getenv("DOT_CODEX_EXE")
		if binary == "" {
			t.Skip("set DOT_CODEX_EXE for the optional CLI test")
		}
		if !filepath.IsAbs(binary) {
			t.Fatal("absolute Codex executable required")
		}
		cliActive.Store(true)
		defer cliActive.Store(false)
		var requests atomic.Int32
		localCPA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/v1/responses" {
				http.NotFound(w, r)
				return
			}
			body, _ := io.ReadAll(r.Body)
			if ojson.GetBytes(body, "model").String() != "dot-gpt-6.3-astra" || !ojson.GetBytes(body, "stream").Bool() {
				t.Error("CLI changed model or stream mode")
			}
			requests.Add(1)
			r.Body = io.NopCloser(bytes.NewReader(body))
			router.ServeHTTP(w, r)
		}))
		defer localCPA.Close()
		dir := t.TempDir()
		result := filepath.Join(dir, "answer.txt")
		cfg := `model_provider = "localtest"
check_for_update_on_startup = false
[model_providers.localtest]
name = "Local CPA"
base_url = "` + localCPA.URL + `/v1"
wire_api = "responses"
env_key = "DOT_FIXTURE_KEY"
request_max_retries = 0
stream_max_retries = 0
[analytics]
enabled = false
`
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0600); err != nil {
			t.Fatal(err)
		}
		run, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(run, "rtk", "bypass", binary, "exec", "--skip-git-repo-check", "--ephemeral", "--sandbox", "read-only", "-m", "dot-gpt-6.3-astra", "-o", result, "dot-offline-check")
		cmd.Dir = dir
		cmd.Env = []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "PATH=" + os.Getenv("PATH"), "TEMP=" + dir, "TMP=" + dir, "USERPROFILE=" + dir, "HOME=" + dir, "CODEX_HOME=" + dir, "DOT_FIXTURE_KEY=local-only", "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost"}
		before := submits.Load()
		out, e := cmd.CombinedOutput()
		answer, _ := os.ReadFile(result)
		if e != nil || strings.TrimSpace(string(answer)) != "pong" || requests.Load() != 1 || submits.Load() != before+1 {
			t.Fatalf("CLI %v requests=%d submits=%d: %.900s", e, requests.Load(), submits.Load()-before, out)
		}
	})
	t.Run("codex-lifecycle", func(t *testing.T) {
		read, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(local, read) {
			t.Fatal("credential modified")
		}
		rotated := bytes.Replace(local, []byte("test-only"), []byte("rotated"), 1)
		if err := os.WriteFile(path, rotated, 0600); err != nil {
			t.Fatal(err)
		}
		token.Store("rotated")
		body := `{` + baseInput + `,"input":"ping"}`
		post("/v1/responses", body, "pong")
		unavailable := func() {
			t.Helper()
			before := prewarms.Load()
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body)))
			if w.Code < 400 || prewarms.Load() != before || strings.Contains(w.Body.String(), "rotated") {
				t.Fatal("unexpected account access", w.Code)
			}
		}
		a.Disabled = true
		if _, err := mgr.Update(ctx, a); err != nil {
			t.Fatal(err)
		}
		unavailable()
		mgr.Remove(ctx, a.ID)
		unavailable()
		key := a.Clone()
		key.ID = "key-only"
		key.Disabled = false
		key.Attributes["auth_kind"] = "apikey"
		key.Attributes["api_key"] = "synthetic"
		if _, err := mgr.Register(ctx, key); err != nil {
			t.Fatal(err)
		}
		unavailable()
		mgr.Remove(ctx, key.ID)
		a.Disabled = false
		if _, err := mgr.Register(ctx, a); err != nil {
			t.Fatal(err)
		}
		post("/v1/responses", body, "pong")
		files, err := os.ReadDir(authDir)
		if err != nil || len(files) != 1 {
			t.Fatal("extra credentials created")
		}
	})
	if interrupts.Load() != 1 {
		t.Fatalf("unexpected interrupt count: %d", interrupts.Load())
	}
}
