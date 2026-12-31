package main

import "testing"

func TestAdmission(t *testing.T) {
	for _, raw := range []string{`{"turn":{"id":"t"}}`, `{"turn":{"id":"t"},"clientUserMessageId":"m","admissionOutcome":"ADD_USER_MESSAGE_RESPONSE_ADMISSION_OUTCOME_STEERED"}`, `{"turn":{"id":"t"},"admissionOutcome":1}`} {
		if id, err := admittedTurn([]byte(raw), "m"); err != nil || id != "t" {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{`{}`, `{"turn":{"id":" "}}`, `{"turn":{"id":12}}`, `{"turn":{"id":"t"},"clientUserMessageId":"other"}`, `{"turn":{"id":"t"},"admissionOutcome":3}`, `{"turn":{"id":"t"},"admissionOutcome":4}`, `{"turn":{"id":"t"},"admissionOutcome":"UNKNOWN"}`, `{"turn":{"id":"t"}`} {
		if _, err := admittedTurn([]byte(raw), "m"); err == nil {
			t.Fatal(raw)
		}
	}
}
