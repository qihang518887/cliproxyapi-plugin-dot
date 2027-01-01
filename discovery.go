package main

import (
	"strings"

	"github.com/MoeForge/moego/ojson"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func upstreamModel(id string) string {
	name, ok := strings.CutPrefix(id, "dot-")
	if !ok {
		return ""
	}
	return name
}

func catalog(h wire.HostClient) (pluginapi.ModelRegistrationResponse, error) {
	c, err := connect(h, &request{})
	if err != nil {
		return pluginapi.ModelRegistrationResponse{Provider: provider}, nil
	}
	req := wire.HTTPRequest{Method: "GET", URL: modelsURL, Headers: c.headers("application/json")}
	raw, err := c.do(req)
	if err != nil {
		return pluginapi.ModelRegistrationResponse{}, err
	}
	return parseModels(raw), nil
}

func parseModels(raw []byte) pluginapi.ModelRegistrationResponse {
	r := pluginapi.ModelRegistrationResponse{Provider: provider}
	for _, m := range ojson.GetBytes(raw, "models").Array() {
		slug := m.Get("slug").String()
		if slug == "" {
			continue
		}
		info := pluginapi.ModelInfo{ID: "dot-" + slug, Object: "model", OwnedBy: provider, DisplayName: m.Get("display_name").String()}
		for _, v := range m.Get("input_modalities").Array() {
			info.SupportedInputModalities = append(info.SupportedInputModalities, v.String())
		}
		for _, v := range m.Get("supported_reasoning_levels").Array() {
			if info.Thinking == nil {
				info.Thinking = &pluginapi.ThinkingSupport{}
			}
			info.Thinking.Levels = append(info.Thinking.Levels, v.Get("effort").String())
		}
		r.Models = append(r.Models, info)
	}
	return r
}
