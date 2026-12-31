package main

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
)

const (
	testPngAB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	testPngBB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
)

var (
	testPngABytes = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x04, 0x00, 0x00, 0x00, 0xb5, 0x1c, 0x0c, 0x02, 0x00, 0x00, 0x00, 0x0b, 0x49, 0x44, 0x41, 0x54, 0x78, 0xda, 0x63, 0x64, 0xf8, 0x0f, 0x00, 0x01, 0x05, 0x01, 0x01, 0x27, 0x18, 0xe3, 0x66, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82}
	testPngBBytes = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0xda, 0x63, 0x64, 0xf8, 0xcf, 0x50, 0x0f, 0x00, 0x03, 0x86, 0x01, 0x80, 0x5a, 0x34, 0x7d, 0x6b, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82}
)

func marshalImageBody(t *testing.T, body obj) ojson.Result {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal image body: %v", err)
	}
	doc := ojson.ParseBytes(raw)
	if !doc.IsObject() {
		t.Fatalf("expected JSON object body, got %s", raw)
	}
	return doc
}

func TestImagePayloadJSONGeneration(t *testing.T) {
	var r request
	r.Model = "gpt-image-2"
	r.Payload = []byte("{\"model\":\"gpt-image-2\",\"prompt\":\"a crisp red dot\",\"n\":2,\"output_format\":\"jpg\",\"size\":\"1024x1024\"}")
	r.Headers = http.Header{"Content-Type": {"application/json"}}
	r.Metadata = map[string]any{}

	route, body, err := imagePayload(r)
	if err != nil {
		t.Fatalf("imagePayload error: %v", err)
	}
	if route != "generations" {
		t.Fatalf("expected route generations, got %q", route)
	}
	doc := marshalImageBody(t, body)
	if doc.Get("n").Int() != 2 {
		t.Fatalf("expected n=2, got %s", doc.Get("n").Raw)
	}
	if doc.Get("output_format").String() != "jpeg" {
		t.Fatalf("expected output_format jpeg for jpg input, got %q", doc.Get("output_format").String())
	}
	if doc.Get("prompt").String() != "a crisp red dot" {
		t.Fatalf("unexpected prompt: %q", doc.Get("prompt").String())
	}
}

func TestImagePayloadRejectsBadNAndEmptyPrompt(t *testing.T) {
	cases := map[string]string{
		"n zero":         "{\"model\":\"gpt-image-2\",\"prompt\":\"draw\",\"n\":0}",
		"n negative":     "{\"model\":\"gpt-image-2\",\"prompt\":\"draw\",\"n\":-1}",
		"n above max":    "{\"model\":\"gpt-image-2\",\"prompt\":\"draw\",\"n\":5}",
		"empty prompt":   "{\"model\":\"gpt-image-2\",\"prompt\":\"\",\"n\":1}",
		"blank prompt":   "{\"model\":\"gpt-image-2\",\"prompt\":\"   \",\"n\":1}",
		"missing prompt": "{\"model\":\"gpt-image-2\",\"n\":1}",
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			var r request
			r.Model = "gpt-image-2"
			r.Payload = []byte(payload)
			r.Headers = http.Header{"Content-Type": {"application/json"}}
			r.Metadata = map[string]any{}

			route, _, err := imagePayload(r)
			if err == nil {
				t.Fatalf("expected error for %s, got route %q", name, route)
			}
		})
	}
}

func TestImagePayloadJSONEditAppendsMaskAndPrompt(t *testing.T) {
	imgURL := "data:image/png;base64," + testPngAB64
	maskURL := "data:image/png;base64," + testPngBB64

	var r request
	r.Model = "gpt-image-2"
	r.Payload = []byte("{\"model\":\"gpt-image-2\",\"prompt\":\"turn it blue\",\"images\":[{\"image_url\":" + quoteJSON(imgURL) + "}],\"mask\":{\"image_url\":" + quoteJSON(maskURL) + "}}")
	r.Headers = http.Header{"Content-Type": {"application/json"}}
	r.Metadata = map[string]any{}

	route, body, err := imagePayload(r)
	if err != nil {
		t.Fatalf("imagePayload edit error: %v", err)
	}
	if route != "edits" {
		t.Fatalf("expected route edits, got %q", route)
	}
	doc := marshalImageBody(t, body)
	imgs := doc.Get("images")
	if !imgs.IsArray() {
		t.Fatalf("expected images array, got %s", imgs.Raw)
	}
	arr := imgs.Array()
	if len(arr) != 2 {
		t.Fatalf("expected 2 images (input + mask appended last), got %d", len(arr))
	}
	if got := arr[0].Get("image_url").String(); got != imgURL {
		t.Fatalf("unexpected first image url: %q", got)
	}
	if got := arr[1].Get("image_url").String(); got != maskURL {
		t.Fatalf("expected mask appended as last image, got %q", got)
	}
	prompt := doc.Get("prompt").String()
	if !strings.HasPrefix(prompt, "turn it blue") || !strings.Contains(strings.ToLower(prompt), "mask") || prompt == "turn it blue" {
		t.Fatalf("expected prompt to append mask instruction, got %q", prompt)
	}
}

func TestImagePayloadMultipartImageArrayToDataURL(t *testing.T) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("model", "gpt-image-2"); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("prompt", "blend these two"); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		name string
		data []byte
	}{{"first.png", testPngABytes}, {"second.png", testPngBBytes}} {
		part, err := mw.CreateFormFile("image[]", tc.name)
		if err != nil {
			t.Fatalf("CreateFormFile %d: %v", i, err)
		}
		if _, err := part.Write(tc.data); err != nil {
			t.Fatalf("write part %d: %v", i, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	var r request
	r.Model = "gpt-image-2"
	r.Payload = buf.Bytes()
	r.Headers = http.Header{"Content-Type": {mw.FormDataContentType()}}
	r.Metadata = map[string]any{}

	route, body, err := imagePayload(r)
	if err != nil {
		t.Fatalf("imagePayload multipart error: %v", err)
	}
	if route != "edits" {
		t.Fatalf("expected route edits for multipart with image[], got %q", route)
	}
	doc := marshalImageBody(t, body)
	imgs := doc.Get("images")
	if !imgs.IsArray() || len(imgs.Array()) != 2 {
		t.Fatalf("expected 2 images from image[], got %s", imgs.Raw)
	}
	arr := imgs.Array()
	want0 := "data:image/png;base64," + testPngAB64
	want1 := "data:image/png;base64," + testPngBB64
	for i, want := range []string{want0, want1} {
		got := arr[i].Get("image_url").String()
		if !strings.HasPrefix(got, "data:image/png;base64,") {
			t.Fatalf("image %d is not a png data URL: %q", i, got)
		}
		if got != want {
			t.Fatalf("image %d data URL mismatch (got len %d, want len %d)", i, len(got), len(want))
		}
	}
	if doc.Get("prompt").String() != "blend these two" {
		t.Fatalf("unexpected multipart prompt: %q", doc.Get("prompt").String())
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
