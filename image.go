package main

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type imageRef struct {
	URL string `json:"image_url"`
}
type imageInput struct {
	Prompt, Quality, Size, Background string
	Format                            string `json:"output_format"`
	N                                 *int
	Images                            []imageRef
	Mask                              *imageRef
	Gif                               json.RawMessage
}

func (in *imageInput) multipart(raw []byte, boundary string) error {
	reader := multipart.NewReader(bytes.NewReader(raw), boundary)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return invalid("invalid multipart body")
		}
		data, err := io.ReadAll(part)
		if err != nil {
			return invalid("invalid multipart field")
		}
		name := part.FormName()
		switch name {
		case "image", "images", "image[]", "images[]", "mask":
			kind := http.DetectContentType(data)
			switch kind {
			case "image/png", "image/jpeg", "image/webp", "image/gif":
			default:
				return invalid("unsupported image type")
			}
			ref := imageRef{URL: "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(data)}
			if name == "mask" {
				in.Mask = &ref
			} else {
				in.Images = append(in.Images, ref)
			}
		case "prompt":
			in.Prompt = string(data)
		case "quality":
			in.Quality = string(data)
		case "size":
			in.Size = string(data)
		case "background":
			in.Background = string(data)
		case "output_format":
			in.Format = string(data)
		case "n":
			n, err := strconv.Atoi(string(data))
			if err != nil {
				return invalid("invalid image count")
			}
			in.N = &n
		}
	}
}

func imagePayload(r request) (string, obj, error) {
	var in imageInput
	kind, params, _ := mime.ParseMediaType(r.Headers.Get("Content-Type"))
	if kind == "multipart/form-data" {
		if err := in.multipart(r.Payload, params["boundary"]); err != nil {
			return "", nil, err
		}
	} else if json.Unmarshal(r.Payload, &in) != nil {
		return "", nil, invalid("invalid image JSON")
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		return "", nil, invalid("image prompt required")
	}
	out := obj{"model": "gpt-image-2"}
	if in.N != nil {
		if *in.N < 1 || *in.N > 4 {
			return "", nil, invalid("image count must be 1..4")
		}
		out["n"] = *in.N
	}
	if in.Gif != nil {
		out["gif"] = in.Gif
	}
	if in.Size != "" {
		out["size"] = in.Size
	}
	switch q := strings.ToLower(in.Quality); q {
	case "low", "medium", "high", "auto":
		out["quality"] = q
	}
	switch bg := strings.ToLower(in.Background); bg {
	case "transparent", "opaque", "auto":
		out["background"] = bg
	}
	switch format := strings.ToLower(in.Format); format {
	case "jpg":
		out["output_format"] = "jpeg"
	case "png", "jpeg", "webp":
		out["output_format"] = format
	}
	route := "generations"
	path, _ := r.Metadata["request_path"].(string)
	if strings.HasSuffix(path, "/edits") || in.Images != nil || in.Mask != nil || kind == "multipart/form-data" {
		if len(in.Images) == 0 {
			return "", nil, invalid("edit requires an image")
		}
		route = "edits"
		if in.Mask != nil {
			in.Images = append(in.Images, *in.Mask)
			prompt += "\n\nNote: the final attached image is an edit mask; modify only the masked/transparent region and preserve the rest."
		}
		for _, im := range in.Images {
			if strings.TrimSpace(im.URL) == "" {
				return "", nil, invalid("missing image_url")
			}
		}
		out["images"] = in.Images
	}
	out["prompt"] = prompt
	return route, out, nil
}

func (c client) image(r request) (*wire.Result, error) {
	route, body, err := imagePayload(r)
	if err != nil {
		return nil, err
	}
	raw, err := c.send(imageURL+route, body)
	if err != nil {
		return nil, err
	}
	images := ojson.GetBytes(raw, "data").Array()
	if len(images) == 0 {
		return nil, pluginabi.NewError("missing_image", "no image returned", 502)
	}
	for _, img := range images {
		if img.Get("b64_json").String() == "" {
			return nil, pluginabi.NewError("missing_image", "missing image data", 502)
		}
	}
	if !r.Stream {
		return &wire.Result{Data: pluginapi.ExecutorResponse{Payload: raw}}, nil
	}
	return async(c.h, r.StreamID, func() error {
		kind := "image_generation.completed"
		if route == "edits" {
			kind = "image_edit.completed"
		}
		for i, img := range images {
			event := obj{"type": kind, "b64_json": img.Get("b64_json").String(), "output_index": i}
			if u := ojson.GetBytes(raw, "usage"); u.Exists() && i == len(images)-1 {
				event["usage"] = json.RawMessage(u.Raw)
			}
			data, err := json.Marshal(event)
			if err != nil {
				return err
			}
			if err = c.h.Do("host.stream.emit", obj{"stream_id": r.StreamID, "payload": []byte("event: " + kind + "\ndata: " + string(data) + "\n\n")}, nil, i == 0); err != nil {
				return err
			}
		}
		return nil
	}), nil
}
