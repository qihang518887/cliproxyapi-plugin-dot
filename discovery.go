package main

import "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

// Keep the public IDs distinct from the built-in Codex catalog.
func upstreamModel(id string) string {
	switch id {
	case "dot-gpt-6.3-astra":
		return "gpt-6.3-astra"
	case "dot-gpt-6.2-sol":
		return "gpt-6.2-sol"
	}
	return ""
}

func catalog() pluginapi.ModelRegistrationResponse {
	var models []pluginapi.ModelInfo
	for _, id := range []string{"dot-gpt-6.3-astra", "dot-gpt-6.2-sol"} {
		levels := []string{"low", "medium", "high"}
		if upstreamModel(id) == "gpt-6.3-astra" {
			levels = append(levels, "ultra", "persistent")
		}
		models = append(models, pluginapi.ModelInfo{ID: id, Object: "model", OwnedBy: provider, DisplayName: id, SupportedInputModalities: []string{"text", "image"}, Thinking: &pluginapi.ThinkingSupport{Levels: levels}})
	}
	return pluginapi.ModelRegistrationResponse{Provider: provider, Models: models}
}
