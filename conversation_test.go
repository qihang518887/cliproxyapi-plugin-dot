package main

import "testing"

func TestConversation(t *testing.T) {
	raw := []byte(`{"input":[{"role":"developer","content":"be concise"},{"role":"user","content":"old"},{"role":"assistant","content":[{"type":"output_text","text":"prior reply"}]},{"role":"user","content":[{"type":"input_text","text":"latest"},{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`)
	for _, tc := range []struct {
		chained bool
		want    string
	}{{false, "User:\nold\n\nAssistant:\nprior reply\n\nUser:\nlatest"}, {true, "latest"}} {
		items, sys := conversation(raw, tc.chained)
		if len(items) != 2 || sys != "be concise" || items[0]["text"].(obj)["text"] != tc.want || items[1]["image"].(obj)["image"].(obj)["url"] != "data:image/png;base64,AA==" {
			t.Fatal(items, sys)
		}
	}
}
