package main

import (
	"os"
	"strings"
)

func localURL() string {
	u := os.Getenv("DOT_LOCAL_TEST")
	if !strings.HasPrefix(u, "http://127.0.0.1:") {
		return ""
	}
	return u
}

var grpcURL = localURL() + "/grpc"
var imageURL = localURL() + "/images/"
