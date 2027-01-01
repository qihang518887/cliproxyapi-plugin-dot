package main

import (
	"net/http"
	"slices"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

func TestModels(t *testing.T) {
	r := parseModels([]byte(`{"models":[{"slug":"future","visibility":"hide","supported_reasoning_levels":[{"effort":"persistent"}]}]}`))
	m := r.Models[0]
	if upstreamModel("gpt-6.3-astra") != "" || upstreamModel(m.ID) != "future" || !slices.Contains(m.Thinking.Levels, "persistent") {
		t.Fatal("incomplete models")
	}
}

func TestRPCFailures(t *testing.T) {
	for code, status := range map[string]int{"8": 429, "UNAUTHENTICATED": 401, "INVALID_ARGUMENT": 400, "14": 503} {
		err := upstreamError(200, http.Header{"Retry-After": {"45"}}, []byte(`{"code":"`+code+`"}`))
		e, ok := err.(*pluginabi.Error)
		if !ok || e.HTTPStatus != status || e.RetryAfterSeconds != 45 {
			t.Error(code, err)
		}
	}
}
