package cliproxy

import (
	"context"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/pluginhost"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	core "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	exec "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/config"
	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// No transport: both execution paths end at in-memory markers.
type dotNativeProbe struct{ core.ProviderExecutor }

func (dotNativeProbe) Identifier() string { return "codex" }
func (dotNativeProbe) Execute(_ context.Context, a *core.Auth, r exec.Request, _ exec.Options) (exec.Response, error) {
	return exec.Response{Payload: []byte("native:" + a.ID + ":" + r.Model)}, nil
}

type dotPluginProbe struct{ api.ProviderExecutor }

func (dotPluginProbe) Identifier() string { return "codex" }
func (dotPluginProbe) Execute(_ context.Context, r api.ExecutorRequest) (api.ExecutorResponse, error) {
	return api.ExecutorResponse{Payload: []byte("plugin:" + r.AuthID + ":" + r.Model)}, nil
}

func (p dotNativeProbe) ExecuteStream(ctx context.Context, a *core.Auth, r exec.Request, o exec.Options) (*exec.StreamResult, error) {
	v, err := p.Execute(ctx, a, r, o)
	ch := make(chan exec.StreamChunk, 1)
	ch <- exec.StreamChunk{Payload: v.Payload}
	close(ch)
	return &exec.StreamResult{Chunks: ch}, err
}

func (p dotPluginProbe) ExecuteStream(ctx context.Context, r api.ExecutorRequest) (api.ExecutorStreamResponse, error) {
	v, err := p.Execute(ctx, r)
	ch := make(chan api.ExecutorStreamChunk, 1)
	ch <- api.ExecutorStreamChunk{Payload: v.Payload}
	close(ch)
	return api.ExecutorStreamResponse{Chunks: ch}, err
}

func TestDotCodexDispatchBoundary(t *testing.T) {
	ctx := t.Context()
	reg := registry.GetGlobalRegistry()
	m := core.NewManager(nil, nil, nil)
	m.RegisterExecutor(dotNativeProbe{})
	h := pluginhost.New()
	defer h.ShutdownAllContext(ctx)
	h.RegisterPluginForTest("dot-probe", api.Plugin{Capabilities: api.Capabilities{ModelRegistrar: pluginStaticModelRegistrar{provider: "codex"}, Executor: dotPluginProbe{}, ExecutorModelScope: api.ExecutorModelScopeStatic, ExecutorAuthProviders: []string{"codex"}, ExecutorInputFormats: []string{"codex"}, ExecutorOutputFormats: []string{"codex"}}})
	h.RegisterModels(ctx, reg)
	h.RegisterExecutors(m, reg)
	s := &Service{cfg: &config.Config{}, pluginHost: h}
	a := &core.Auth{ID: "synthetic-dot", Provider: "codex", Status: core.StatusActive, Attributes: map[string]string{"auth_kind": "oauth", "plan_type": "plus"}}
	defer reg.UnregisterClient(a.ID)
	if _, err := m.Register(ctx, a); err != nil {
		t.Fatal(err)
	}
	s.registerModelsForAuth(ctx, a)
	m.RefreshSchedulerEntry(a.ID)
	model := pluginStaticGlobalModel
	providers := reg.GetModelProviders(model)
	if len(providers) != 1 || providers[0] != "codex" {
		t.Fatal("unexpected providers", providers)
	}
	r, err := m.Execute(ctx, providers, exec.Request{Model: model, Payload: []byte(`{"input":"ping"}`)}, exec.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(r.Payload))
	if string(r.Payload) != "native:"+a.ID+":"+model {
		t.Fatal("host dispatch changed; check extension support")
	}
	direct, err := h.ExecutePluginExecutor(ctx, "dot-probe", exec.Request{Model: model, Format: "codex", Payload: []byte(`{"input":"ping"}`)}, exec.Options{SourceFormat: "codex", ResponseFormat: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(direct.Payload))
	if string(direct.Payload) != "plugin::"+model {
		t.Fatal("check direct plugin credential handling")
	}
	t.Run("stream", func(t *testing.T) {
		req := exec.Request{Model: model, Format: "codex", Payload: []byte(`{"input":"ping","stream":true}`)}
		opts := exec.Options{Stream: true, SourceFormat: "codex", ResponseFormat: "codex"}
		check := func(result *exec.StreamResult, err error, want string) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			var data []byte
			for chunk := range result.Chunks {
				if chunk.Err != nil {
					t.Fatal(chunk.Err)
				}
				data = append(data, chunk.Payload...)
			}
			if string(data) != want {
				t.Fatalf("got %q, want %q", data, want)
			}
		}
		native, e := m.ExecuteStream(ctx, providers, req, opts)
		check(native, e, "native:"+a.ID+":"+model)
		plugin, e := h.ExecutePluginExecutorStream(ctx, "dot-probe", req, opts)
		check(plugin, e, "plugin::"+model)
	})
	a.Disabled = true
	s.registerModelsForAuth(ctx, a)
	if len(reg.GetModelProviders(model)) != 0 {
		t.Fatal("disabled account still publishes extension")
	}
	key := &core.Auth{ID: "synthetic-key", Provider: "codex", Status: core.StatusActive, Attributes: map[string]string{"auth_kind": "apikey", "api_key": "synthetic"}}
	if key.AuthKind() != "apikey" {
		t.Fatal("invalid API key fixture")
	}
	defer reg.UnregisterClient(key.ID)
	s.registerModelsForAuth(ctx, key)
	// Document the stock host boundary, not the desired extension policy.
	if p := reg.GetModelProviders(model); len(p) != 1 || p[0] != "codex" {
		t.Fatal("recheck static model eligibility on this host version")
	}
	s.cfg.CodexKey = []config.CodexKey{{APIKey: "synthetic", ExcludedModels: []string{"plugin-static-*"}}}
	if resolveConfigCodexKeyForConfig(s.cfg, key) == nil {
		t.Fatal("key did not match fixture config")
	}
	s.registerModelsForAuth(ctx, key)
	if len(reg.GetModelProviders(model)) != 0 {
		t.Fatal("per-key exclusion did not suppress extension")
	}
	a.Disabled = false
	s.registerModelsForAuth(ctx, a)
	for _, entry := range reg.GetModelsForClient(key.ID) {
		if entry.ID == model {
			t.Fatal("excluded model leaked to key")
		}
	}
	if len(reg.GetModelProviders(model)) != 1 {
		t.Fatal("per-key exclusion affected OAuth")
	}
	reg.UnregisterClient(key.ID)
	s.registerModelsForAuth(ctx, a)
	before := reg.GetModelsForClient(a.ID)
	if len(before) < 3 || len(reg.GetModelProviders(model)) == 0 {
		t.Fatal("missing native or plugin models")
	}
	h.ShutdownAllContext(ctx)
	s.registerModelsForAuth(ctx, a)
	after := reg.GetModelsForClient(a.ID)
	expected := map[string]bool{}
	for _, entry := range before {
		if entry.ID != model && entry.ID != pluginStaticCredentialModel {
			expected[entry.ID] = true
		}
	}
	for _, entry := range after {
		if !expected[entry.ID] {
			t.Fatal("unexpected model after unload", entry.ID)
		}
		delete(expected, entry.ID)
	}
	if len(expected) != 0 {
		t.Fatal("native models missing after unload", expected)
	}
	if len(after) != len(before)-2 || len(reg.GetModelProviders(model)) > 0 {
		t.Fatal("extension not withdrawn on catalog rebuild")
	}
}
