package main

import (
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// Only retain the two request fields; the host owns storage and refresh.
type credential struct {
	Type     string `json:"type"`
	Disabled bool   `json:"disabled"`
	Account  string `json:"account_id"`
	Token    string `json:"access_token"`
}

func connect(h wire.HostClient, r *request) (client, error) {
	var listed pluginapi.HostAuthModelsResponse
	if err := h.Do("host.auth.models", pluginapi.HostAuthModelsRequest{}, &listed, false); err != nil {
		return client{}, pluginabi.NewError("auth_catalog", "Codex account lookup failed", 503)
	}
	for _, ref := range listed.Credentials {
		if ref.Provider != "codex" || ref.AuthIndex == "" {
			continue
		}
		key := pluginapi.HostAuthGetRequest{AuthIndex: ref.AuthIndex}
		var state pluginapi.HostAuthGetRuntimeResponse
		if h.Do("host.auth.get_runtime", key, &state, false) != nil {
			continue
		}
		a := state.Auth
		if a.Provider != "codex" || a.ID != ref.ID || a.Disabled || a.Unavailable || a.RuntimeOnly || a.AccountType != "oauth" || a.Status == "disabled" {
			continue
		}
		var raw pluginapi.HostAuthGetResponse
		if h.Do("host.auth.get", key, &raw, false) != nil || raw.AuthIndex != ref.AuthIndex {
			continue
		}
		var auth credential
		err := json.Unmarshal(raw.JSON, &auth)
		clear(raw.JSON)
		if err != nil || auth.Disabled || auth.Type != "codex" || strings.TrimSpace(auth.Account) == "" || strings.TrimSpace(auth.Token) == "" || strings.ContainsAny(auth.Token+auth.Account, "\r\n") {
			continue
		}
		r.AuthID = ref.ID
		return client{h, r.Callback, auth}, nil
	}
	return client{}, pluginabi.NewError("codex_login_required", "No available file-backed Codex OAuth account", 503)
}
