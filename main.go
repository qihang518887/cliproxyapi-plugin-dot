package main

import "C"
import (
	"unsafe"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2/native"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const provider = "codex-aeon"

// Release builds supply the port maintainer and repository via -ldflags -X.
var author = "Local build (based on DaBinBinah/chatgpt-dot-bridge)"
var repository = "https://example.invalid/cliproxyapi-plugin-dot"

//export cliproxy_plugin_init_v2
func cliproxy_plugin_init_v2(host, plugin unsafe.Pointer) C.int {
	return C.int(native.Init(host, plugin, invoke, nil))
}

func main() {}

type request struct {
	pluginapi.ExecutorRequest
	Callback string `json:"host_callback_id"`
	StreamID string `json:"stream_id"`
}

func invoke(c *wire.Call) (*wire.Result, error) {
	switch c.Method() {
	case "plugin.quiesce":
		sessions.Lock()
		clear(sessions.entries)
		sessions.Unlock()
		return nil, nil
	case "plugin.register", "plugin.reconfigure":
		formats := []string{"codex", "openai-response"}
		return &wire.Result{Data: obj{
			"schema_version": pluginabi.SchemaVersion,
			"metadata":       pluginapi.Metadata{Name: provider, Version: "0.2.2-dev", Author: author, GitHubRepository: repository},
			"capabilities": obj{
				"model_registrar": true, "model_router": true, "executor": true, "executor_model_scope": "static",
				"executor_input_formats": formats, "executor_output_formats": formats,
			},
		}}, nil
	case "model.register":
		models, err := catalog(c.HostClient())
		if err != nil {
			return nil, err
		}
		return &wire.Result{Data: models}, nil
	case "model.route":
		var r pluginapi.ModelRouteRequest
		if err := c.Decode(&r); err != nil {
			return nil, err
		}
		route := pluginapi.ModelRouteResponse{}
		if upstreamModel(r.RequestedModel) != "" {
			route.Handled = true
			route.TargetKind = pluginapi.ModelRouteTargetSelf
		}
		return &wire.Result{Data: route}, nil
	case "executor.identifier":
		return &wire.Result{Data: map[string]string{"identifier": provider}}, nil
	case "executor.execute", "executor.execute_stream":
		var r request
		if err := c.Decode(&r); err != nil {
			return nil, err
		}
		r.Stream = c.Method() == "executor.execute_stream"
		return execute(c.HostClient(), r)
	default:
		return nil, pluginabi.NewError("unknown_method", c.Method())
	}
}
