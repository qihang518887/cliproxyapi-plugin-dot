package main

import (
	"math"
	"os"
	"testing"
	"time"
)

func almostEqualQuota(a, b float64) bool {
	return math.Abs(a-b) < 1e-12
}

func TestDecodeQuotaFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/fixtures/quota.json")
	if err != nil {
		t.Fatalf("read quota fixture: %v", err)
	}
	resp, err := decodeQuota(raw)
	if err != nil {
		t.Fatalf("decodeQuota(fixture) error: %v", err)
	}
	if resp.Subscription == nil || resp.Subscription.Plan != "Plus" {
		t.Fatalf("unexpected subscription: %+v", resp.Subscription)
	}
	if len(resp.Groups) != 1 || len(resp.Groups[0].Buckets) != 2 {
		t.Fatalf("unexpected groups: %+v", resp.Groups)
	}
	b0 := resp.Groups[0].Buckets[0]
	if b0.Window != "5h" || b0.RemainingFraction != 0.875 {
		t.Fatalf("unexpected primary bucket: %+v", b0)
	}
	if b0.ResetTime != time.Unix(1890000000, 0).UTC().Format(time.RFC3339) {
		t.Fatalf("unexpected primary reset time: %q", b0.ResetTime)
	}
	checkRFC3339UTC(t, b0.ResetTime)

	b1 := resp.Groups[0].Buckets[1]
	if b1.Window != "7d" || !almostEqualQuota(b1.RemainingFraction, 0.5475) {
		t.Fatalf("unexpected secondary bucket: %+v", b1)
	}
	if b1.ResetTime != time.Unix(1890604800, 0).UTC().Format(time.RFC3339) {
		t.Fatalf("unexpected secondary reset time: %q", b1.ResetTime)
	}
	if len(resp.Summary) != 0 {
		t.Fatalf("unexpected summary for hasCredits=false: %+v", resp.Summary)
	}
}

func TestDecodeQuotaByLimitIDAndNumericFields(t *testing.T) {
	raw := []byte("{\"rateLimitsByLimitId\":{\"values\":{\"codex\":{\"planType\":\"PLAN_TYPE_PRO\",\"primary\":{\"usedPercent\":12.34,\"windowDurationMins\":300,\"resetsAt\":1890000000},\"secondary\":{\"usedPercent\":\"45.125\",\"windowDurationMins\":\"10080\",\"resetsAt\":\"1890604800\"},\"credits\":{\"hasCredits\":true,\"balance\":\"123.45\"}}}}}")
	resp, err := decodeQuota(raw)
	if err != nil {
		t.Fatalf("decodeQuota error: %v", err)
	}
	if resp.Subscription == nil || resp.Subscription.Plan != "Pro" {
		t.Fatalf("unexpected plan: %+v", resp.Subscription)
	}
	bs := resp.Groups[0].Buckets
	if len(bs) != 2 {
		t.Fatalf("expected 2 buckets, got %d", len(bs))
	}
	if bs[0].Window != "5h" || !almostEqualQuota(bs[0].RemainingFraction, 0.8766) {
		t.Fatalf("precision lost on 12.34 usedPercent: %+v", bs[0])
	}
	if bs[1].Window != "7d" || !almostEqualQuota(bs[1].RemainingFraction, 0.54875) {
		t.Fatalf("precision lost on 45.125 usedPercent: %+v", bs[1])
	}
	checkRFC3339UTC(t, bs[0].ResetTime)
	checkRFC3339UTC(t, bs[1].ResetTime)
	if len(resp.Summary) != 1 || resp.Summary[0].Key != "credits_balance" || !almostEqualQuota(resp.Summary[0].Value, 123.45) {
		t.Fatalf("unexpected credits summary: %+v", resp.Summary)
	}
}

func TestDecodeQuotaPrefersDirectRateLimitsAndDefaultWindows(t *testing.T) {
	raw := []byte("{\"rateLimits\":{\"primary\":{\"usedPercent\":\"100\",\"resetsAt\":\"1890000000\"}},\"rateLimitsByLimitId\":{\"values\":{\"codex\":{\"primary\":{\"usedPercent\":\"1\",\"resetsAt\":\"1890000001\"}}}}}")
	resp, err := decodeQuota(raw)
	if err != nil {
		t.Fatalf("decodeQuota error: %v", err)
	}
	if resp.Subscription != nil {
		t.Fatalf("expected nil subscription when planType absent, got %+v", resp.Subscription)
	}
	bs := resp.Groups[0].Buckets
	if len(bs) != 1 || bs[0].Window != "5h" || bs[0].RemainingFraction != 0 {
		t.Fatalf("expected single exhausted 5h bucket, got %+v", bs)
	}
}

func TestDecodeQuotaRejectsInvalidInputs(t *testing.T) {
	cases := map[string]string{
		"empty input":              "",
		"malformed json":           "{\"rateLimits\":",
		"missing rateLimits":       "{\"rateLimitsByLimitId\":{\"values\":{}}}",
		"empty rateLimits object":  "{\"rateLimits\":{}}",
		"null windows":             "{\"rateLimits\":{\"primary\":null,\"secondary\":null}}",
		"primary missing percent":  "{\"rateLimits\":{\"primary\":{\"resetsAt\":\"1890000000\"}}}",
		"percent non numeric":      "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"abc\",\"resetsAt\":\"1890000000\"}}}",
		"percent empty string":     "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"\",\"resetsAt\":\"1890000000\"}}}",
		"percent bool":             "{\"rateLimits\":{\"primary\":{\"usedPercent\":true,\"resetsAt\":\"1890000000\"}}}",
		"percent negative":         "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"-0.1\",\"resetsAt\":\"1890000000\"}}}",
		"percent over 100":         "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"100.01\",\"resetsAt\":\"1890000000\"}}}",
		"missing resetsAt":         "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\"}}}",
		"non numeric resetsAt":     "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"soon\"}}}",
		"zero resetsAt":            "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"0\"}}}",
		"overflow resetsAt":        "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"999999999999999\"}}}",
		"bad duration mins":        "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"1890000000\",\"windowDurationMins\":\"oops\"}}}",
		"zero duration mins":       "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"1890000000\",\"windowDurationMins\":0}}}",
		"negative duration mins":   "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"1890000000\",\"windowDurationMins\":\"-30\"}}}",
		"valid primary bad second": "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"1890000000\"},\"secondary\":{\"usedPercent\":\"oops\",\"resetsAt\":\"1890604800\"}}}",
		"byLimitId invalid values": "{\"rateLimitsByLimitId\":{\"values\":[]}}",
		"planType in rl nonstring": "{\"rateLimits\":{\"planType\":42,\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"1890000000\"}}}",
		"credits balance missing":  "{\"rateLimits\":{\"primary\":{\"usedPercent\":\"10\",\"resetsAt\":\"1890000000\"},\"credits\":{\"hasCredits\":true}}}",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if resp, err := decodeQuota([]byte(body)); err == nil {
				t.Fatalf("expected error for %s, got %+v", name, resp)
			}
		})
	}
}

func checkRFC3339UTC(t *testing.T, s string) {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("resetTime %q is not RFC3339: %v", s, err)
	}
	_, offset := tm.Zone()
	if offset != 0 {
		t.Fatalf("resetTime %q is not UTC (offset %d)", s, offset)
	}
}
