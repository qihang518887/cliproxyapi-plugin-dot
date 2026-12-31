package main

import (
	"bytes"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

type attachment struct {
	once sync.Once
	c    client
	id   string
	done bool
	buf  []byte
}

func (c client) attach(thread string) (*attachment, error) {
	r, err := c.post(grpcURL, rpcBody("ThreadService/Attach", obj{"threadId": thread}), "application/x-ndjson")
	if err != nil {
		return nil, err
	}
	var res struct {
		Status  int         `json:"status_code"`
		Headers http.Header `json:"headers"`
		ID      string      `json:"stream_id"`
	}
	if err = c.h.Do("host.http.do_stream", r, &res, false); err != nil {
		return nil, err
	}
	s := &attachment{c: c, id: res.ID}
	if err = upstreamError(res.Status, res.Headers, nil); err != nil {
		s.close()
		return nil, err
	}
	if res.ID == "" {
		return nil, pluginabi.NewError("missing_stream", "missing ASB stream", 502)
	}
	return s, nil
}

func (s *attachment) close() {
	if s.id != "" {
		s.once.Do(func() { _ = s.c.h.Do("host.http.stream_close", obj{"stream_id": s.id}, nil, false) })
	}
}

// Collect adjacent parallel requests until Dot waits for client results.
func (s *attachment) nextToolFrame() ([]byte, error) {
	finished := make(chan struct{})
	timer := time.AfterFunc(250*time.Millisecond, func() { s.close(); close(finished) })
	line, err := s.next()
	if !timer.Stop() {
		<-finished
		if err != nil {
			return nil, io.EOF
		}
	}
	return line, err
}

func (s *attachment) next() ([]byte, error) {
	for {
		i := bytes.IndexByte(s.buf, 10)
		if i < 0 && s.done {
			i = len(s.buf)
			if i == 0 {
				return nil, io.EOF
			}
		}
		if i >= 0 {
			line := bytes.TrimSpace(s.buf[:i])
			s.buf = s.buf[min(i+1, len(s.buf)):]
			if len(line) > 0 {
				return line, nil
			}
			continue
		}
		var chunk struct {
			Payload []byte `json:"payload"`
			Error   string `json:"error"`
			Done    bool   `json:"done"`
		}
		if err := s.c.h.Do("host.http.stream_read", obj{"stream_id": s.id}, &chunk, false); err != nil {
			return nil, err
		}
		if chunk.Error != "" {
			return nil, pluginabi.NewError(pluginabi.ErrorCodeStreamTruncated, "ASB read failed", 502)
		}
		s.done = chunk.Done
		s.buf = append(s.buf, chunk.Payload...)
	}
}
