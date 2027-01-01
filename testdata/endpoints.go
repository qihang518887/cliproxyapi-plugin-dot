package main

import (
	"os"
	"path/filepath"
	"strings"
)

func localURL() string {
	data, err := os.ReadFile(filepath.Join(os.Getenv("DOT_TEST_DIR"), "mock-url"))
	if err != nil {
		return ""
	}
	u := string(data)
	if !strings.HasPrefix(u, "http://127.0.0.1:") {
		return ""
	}
	return u
}

var modelsURL = localURL() + "/models"
var grpcURL = localURL() + "/grpc"
var imageURL = localURL() + "/images/"
