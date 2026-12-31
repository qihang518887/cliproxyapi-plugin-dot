package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const (
	defaultPrimaryWindowMins   = 300
	defaultSecondaryWindowMins = 10080
	maxRFC3339UnixSeconds      = 253402300799 // 9999-12-31T23:59:59Z
)

// decodeQuota converts a raw ASB ReadAccountRateLimits JSON body into normalized host quota.
// It is pure parsing only: no network calls and no host registration.
func decodeQuota(raw []byte) (pluginapi.QuotaFetchResponse, error) {
	var resp pluginapi.QuotaFetchResponse
	var root map[string]json.RawMessage
	if err := json.Unmarshal(raw, &root); err != nil {
		return resp, fmt.Errorf("decode quota response: %w", err)
	}

	rlRaw := nonNullRaw(root["rateLimits"])
	if len(rlRaw) == 0 {
		byIDRaw := nonNullRaw(root["rateLimitsByLimitId"])
		if len(byIDRaw) == 0 {
			return resp, fmt.Errorf("quota response missing rateLimits")
		}
		var byID map[string]json.RawMessage
		if err := json.Unmarshal(byIDRaw, &byID); err != nil {
			return resp, fmt.Errorf("decode rateLimitsByLimitId: %w", err)
		}
		var values map[string]json.RawMessage
		if err := json.Unmarshal(nonNullRaw(byID["values"]), &values); err != nil {
			return resp, fmt.Errorf("decode rateLimitsByLimitId.values: %w", err)
		}
		rlRaw = nonNullRaw(values["codex"])
		if len(rlRaw) == 0 {
			return resp, fmt.Errorf("rateLimitsByLimitId missing codex entry")
		}
	}

	var rl map[string]json.RawMessage
	if err := json.Unmarshal(rlRaw, &rl); err != nil {
		return resp, fmt.Errorf("decode rateLimits object: %w", err)
	}

	buckets := make([]pluginapi.QuotaBucket, 0, 2)
	if p := nonNullRaw(rl["primary"]); len(p) > 0 {
		b, err := decodeQuotaWindow(p, defaultPrimaryWindowMins, true)
		if err != nil {
			return resp, fmt.Errorf("primary window: %w", err)
		}
		buckets = append(buckets, b)
	}
	if s := nonNullRaw(rl["secondary"]); len(s) > 0 {
		b, err := decodeQuotaWindow(s, defaultSecondaryWindowMins, false)
		if err != nil {
			return resp, fmt.Errorf("secondary window: %w", err)
		}
		buckets = append(buckets, b)
	}
	if len(buckets) == 0 {
		return resp, fmt.Errorf("rateLimits has neither primary nor secondary window")
	}

	if planRaw := nonNullRaw(rl["planType"]); len(planRaw) > 0 {
		var planType string
		if err := json.Unmarshal(planRaw, &planType); err != nil {
			return resp, fmt.Errorf("invalid planType: %w", err)
		}
		if plan := formatQuotaPlan(planType); plan != "" {
			resp.Subscription = &pluginapi.QuotaSubscription{Plan: plan}
		}
	}

	if creditsRaw := nonNullRaw(rl["credits"]); len(creditsRaw) > 0 {
		var credits map[string]json.RawMessage
		if err := json.Unmarshal(creditsRaw, &credits); err != nil {
			return resp, fmt.Errorf("decode credits: %w", err)
		}
		if hcRaw := nonNullRaw(credits["hasCredits"]); len(hcRaw) > 0 {
			var hasCredits bool
			if err := json.Unmarshal(hcRaw, &hasCredits); err != nil {
				return resp, fmt.Errorf("invalid credits.hasCredits: %w", err)
			}
			if hasCredits {
				balance, err := parseQuotaFloat(credits["balance"])
				if err != nil {
					return resp, fmt.Errorf("credits.balance: %w", err)
				}
				resp.Summary = append(resp.Summary, pluginapi.QuotaMetric{
					Key:    "credits_balance",
					Label:  "Credits balance",
					Value:  balance,
					Format: "number",
				})
			}
		}
	}

	resp.Groups = []pluginapi.QuotaGroup{{
		DisplayName: "Codex plan limits",
		Buckets:     buckets,
	}}
	return resp, nil
}

func nonNullRaw(raw json.RawMessage) json.RawMessage {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return nil
	}
	return raw
}

func decodeQuotaWindow(raw json.RawMessage, defaultMins int64, isPrimary bool) (pluginapi.QuotaBucket, error) {
	var w map[string]json.RawMessage
	if err := json.Unmarshal(raw, &w); err != nil {
		return pluginapi.QuotaBucket{}, fmt.Errorf("invalid window object: %w", err)
	}

	used, err := parseQuotaFloat(w["usedPercent"])
	if err != nil {
		return pluginapi.QuotaBucket{}, fmt.Errorf("usedPercent: %w", err)
	}
	if used < 0 || used > 100 {
		return pluginapi.QuotaBucket{}, fmt.Errorf("usedPercent %.6g out of range [0, 100]", used)
	}

	mins := defaultMins
	if mr := nonNullRaw(w["windowDurationMins"]); len(mr) > 0 {
		m, err := parseQuotaFloat(mr)
		if err != nil {
			return pluginapi.QuotaBucket{}, fmt.Errorf("windowDurationMins: %w", err)
		}
		if m <= 0 || math.Trunc(m) != m || m > 1<<20 {
			return pluginapi.QuotaBucket{}, fmt.Errorf("invalid windowDurationMins %.6g", m)
		}
		mins = int64(m)
	}

	resetSec, err := parseQuotaFloat(w["resetsAt"])
	if err != nil {
		return pluginapi.QuotaBucket{}, fmt.Errorf("resetsAt: %w", err)
	}
	if resetSec < 1 || resetSec > maxRFC3339UnixSeconds {
		return pluginapi.QuotaBucket{}, fmt.Errorf("resetsAt unix seconds %.6g out of range", resetSec)
	}
	sec := math.Floor(resetSec)
	nsec := math.Round((resetSec - sec) * 1e9)
	if nsec >= 1e9 {
		sec++
		nsec -= 1e9
	}

	var window string
	if isPrimary {
		if mins == 300 {
			window = "5h"
		} else {
			window = fmt.Sprintf("%dh", int64(math.Round(float64(mins)/60)))
		}
	} else {
		if mins >= 10080 {
			window = "7d"
		} else {
			window = fmt.Sprintf("%dd", int64(math.Round(float64(mins)/1440)))
		}
	}

	return pluginapi.QuotaBucket{
		Window:            window,
		RemainingFraction: 1 - used/100,
		ResetTime:         time.Unix(int64(sec), int64(nsec)).UTC().Format(time.RFC3339),
		Description:       fmt.Sprintf("%.2f%% used", used),
	}, nil
}

// parseQuotaFloat accepts JSON numbers or numeric strings without collapsing to integers.
func parseQuotaFloat(raw json.RawMessage) (float64, error) {
	clean := nonNullRaw(raw)
	s := strings.TrimSpace(string(clean))
	if s == "" {
		return 0, fmt.Errorf("missing value")
	}
	if strings.HasPrefix(s, "\"") {
		var str string
		if err := json.Unmarshal(clean, &str); err != nil {
			return 0, fmt.Errorf("invalid string number: %w", err)
		}
		s = strings.TrimSpace(str)
		if s == "" {
			return 0, fmt.Errorf("empty numeric string")
		}
	} else if s[0] != '-' && (s[0] < '0' || s[0] > '9') {
		return 0, fmt.Errorf("not a JSON number or string")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("parse number %q: %w", s, err)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("non-finite number %q", s)
	}
	return v, nil
}

func formatQuotaPlan(planType string) string {
	s := strings.TrimSpace(planType)
	if strings.HasPrefix(strings.ToUpper(s), "PLAN_TYPE_") {
		s = s[len("PLAN_TYPE_"):]
	}
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
