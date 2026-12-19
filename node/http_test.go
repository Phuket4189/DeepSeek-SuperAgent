package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLoopbackBoundary(t *testing.T) {
	a := &agent{addr: "127.0.0.1:17735", token: randomID()}
	for _, tc := range []struct {
		method, path, host, origin, op string
		auth                           bool
		status                         int
	}{
		{"GET", "/", "", "", "", false, 200},
		{"GET", "/", "other.example", "", "", false, 403},
		{"GET", "/known_hosts", "", "", "", false, 404},
		{"POST", "/rpc", "", "https://outside.example", "submit", true, 403},
		{"POST", "/rpc", "", "", "submit", false, 403},
		{"POST", "/rpc", "", "", "poll", true, 400},
		{"POST", "/rpc", "", "", "finish", true, 400},
		{"POST", "/rpc", "", "", "hello", true, 400},
		{"POST", "/rpc", "", "", "infer", true, 400},
		{"POST", "/rpc", "", "", "file_observed", true, 400},
		{"POST", "/rpc", "", "https://outside.example", "decide", true, 403},
		{"POST", "/rpc", "", "", "sense_mode", false, 403},
		{"POST", "/rpc", "", "", "watch", true, 503},
		{"POST", "/rpc", "", "", "state", true, 503},
	} {
		data, _ := json.Marshal(Object{"op": tc.op, "data": Object{}})
		r := httptest.NewRequest(tc.method, "http://"+a.addr+tc.path, strings.NewReader(string(data)))
		if tc.host != "" {
			r.Host = tc.host
		}
		if tc.auth {
			r.Header.Set("X-SuperAgent", a.token)
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		a.ServeHTTP(rec, r)
		if rec.Code != tc.status {
			t.Fatalf("wrong status: %+v got %d", tc, rec.Code)
		}
		if rec.Code == 200 && (!strings.Contains(rec.Body.String(), a.token) || rec.Header().Get("Content-Security-Policy") == "") {
			t.Fatal("missing session or CSP")
		}
		if rec.Code != 200 && strings.Contains(rec.Body.String(), a.token) {
			t.Fatal("token disclosed in error")
		}
	}
}
func TestRPCMultiplexing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c := &connection{done: make(chan struct{}), send: make(chan []byte, 4), cancel: func() {}}
	reader, writer := io.Pipe()
	defer writer.Close()
	go c.read(reader)
	results := make(chan bool, 2)
	for _, op := range []string{"alpha", "bravo"} {
		go func(name string) {
			var s string
			err := c.call(ctx, name, Object{}, &s)
			results <- err == nil && s == name
		}(op)
	}
	requests := make([]struct {
		ID uint64
		Op string
	}, 2)
	for i := range requests {
		select {
		case raw := <-c.send:
			if err := json.Unmarshal(raw, &requests[i]); err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("send timed out")
		}
	}
	encoder := json.NewEncoder(writer)
	for i := 1; i >= 0; i-- {
		if err := encoder.Encode(Object{"ok": true, "id": requests[i].ID, "data": requests[i].Op}); err != nil {
			t.Fatal(err)
		}
	}
	if !<-results || !<-results {
		t.Fatal("mixed concurrent responses")
	}
	c.stop()
	if err := c.call(ctx, "closed", Object{}, nil); err == nil {
		t.Fatal("disconnected call succeeded")
	}
}
