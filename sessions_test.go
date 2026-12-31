package main

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsolatedClaim(t *testing.T) {
	who := owner{"auth-a", "account-a", "model"}
	s := session{owner: who, thread: "original", calls: []toolCall{{callID: "call1"}, {callID: "call2"}}}
	remember("only", s)
	answers := map[string]string{"call2": "ok", "call1": "ok"}
	for _, other := range []owner{{"auth-b", who.account, who.model}, {who.auth, "account-b", who.model}, {who.auth, who.account, "other"}} {
		if _, err := claim(other, "only", answers); err == nil {
			t.Fatal("foreign session claimed")
		}
	}
	if _, err := claim(who, "", map[string]string{"call1": "one"}); err == nil {
		t.Fatal("incomplete output accepted")
	}
	if _, err := claim(who, "wrong", answers); err == nil {
		t.Fatal("wrong response accepted")
	}
	var wg sync.WaitGroup
	var won atomic.Int32
	for range 10 {
		wg.Go(func() {
			if got, err := claim(who, "", answers); err == nil && got.thread == "original" {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 {
		t.Fatalf("claim count %d", won.Load())
	}
	s.expires = time.Unix(0, 0)
	sessions.entries["expired"] = s
	defer delete(sessions.entries, "expired")
	if _, err := claim(who, "expired", answers); err == nil {
		t.Fatal("expired session accepted")
	}
}

func TestTrailingResults(t *testing.T) {
	v, err := trailingResults([]byte(`{"input":[{"type":"function_call_output","call_id":"past"},{"role":"user","content":"new"},{"type":"function_call_output","call_id":"new","output":[{"type":"input_text","text":"yes"}]}]}`))
	if err != nil || len(v) != 1 || v["new"] != "yes" {
		t.Fatal(v, err)
	}
	if _, err = trailingResults([]byte(`{"input":[{"type":"function_call_output","call_id":"dup"},{"type":"function_call_output","call_id":"dup"}]}`)); err == nil {
		t.Fatal("duplicate results accepted")
	}
}
