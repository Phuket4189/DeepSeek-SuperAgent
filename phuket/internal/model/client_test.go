package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderBoundary(t *testing.T) {
	for _, raw := range []string{"http://example.com", "file:///path", "https://a:b@example.com", "https://example.com/v1?t=a", "http://localhost", "https://example.com/#token"} {
		if _, e := New(raw, "fixture", "local-fixture"); e == nil {
			t.Fatal(raw)
		}
	}
}
func TestLocalModelContracts(t *testing.T) {
	for _, test := range []struct {
		label, answer string
		good          bool
	}{
		{"accepted", `{"steps":["fingerprint","compose","verify"]}`, true},
		{"extra", `{"steps":["compose","verify"],"path":"/outside"}`, false},
		{"multiple", `{"steps":[]}{"extra":true}`, false},
		{"sensitive", "local-fixture", false},
	} {
		t.Run(test.label, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer local-fixture" {
					t.Error("bad request")
				}
				body, _ := io.ReadAll(r.Body)
				if strings.Contains(string(body), "local-fixture") {
					t.Error("key leaked")
				}
				answer, _ := json.Marshal(test.answer)
				fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%s}}],"usage":{"total_tokens":15}}`, answer)
			}))
			defer server.Close()
			c, err := New(server.URL+"/v1", "fixture", "local-fixture")
			if err != nil {
				t.Fatal(err)
			}
			steps, n, err := c.Plan(context.Background(), "统计", []string{"fingerprint", "compose", "verify"})
			if (err == nil) != test.good || n != 15 || test.good && len(steps) != 3 {
				t.Fatalf("%v %d %v", steps, n, err)
			}
		})
	}
}
func TestRedirectNotFollowed(t *testing.T) {
	dest := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("redirect followed") }))
	defer dest.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dest.URL, 307) }))
	defer s.Close()
	c, _ := New(s.URL, "fixture", "local-fixture")
	if _, _, err := c.Compose(t.Context(), "hello", ""); err == nil {
		t.Fatal("redirect accepted")
	}
}
