package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/engine"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/local"
)

func TestSessionAndBoundaries(t *testing.T) {
	s, err := local.Open(filepath.Join(t.TempDir(), "local"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	e, err := engine.New(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	ep := Endpoint{"127.0.0.1:17609", "local-owner"}
	srv := New(s, e, ep, nil, nil)
	call := func(path, origin, token, raw string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "http://"+ep.Address+path, strings.NewReader(raw))
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Phuket-Session", token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %d: %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	state := `{"op":"state"}`
	call("/v1", "", "", state, 403)
	call("/v1", "https://unrelated.invalid", ep.Token, state, 403)
	call("/v1?query", "", ep.Token, state, 403)
	call("/v1", "", ep.Token, state, 200)
	ticket := srv.Ticket()
	srv.tickets[ticket] = time.Now().Add(-time.Second)
	call("/session", "", ticket, "{}", 403)
	ticket = srv.Ticket()
	var session struct{ Session string }
	if err = json.Unmarshal([]byte(call("/session", "", ticket, "{}", 200)), &session); err != nil {
		t.Fatal(err)
	}
	call("/session", "", ticket, "{}", 403)
	call("/v1", "", session.Session, state, 200)
	call("/v1", "", session.Session, `{"op":"ticket"}`, 403)
	call("/v1", "", session.Session, `{"op":"stop"}`, 403)
	call("/v1", "", session.Session, `{"op":"submit","submit":{"path":"outside"}}`, 400)
	call("/v1", "", session.Session, `{"op":"state"}{}`, 400)
	job := call("/v1", "", session.Session, `{"op":"submit","submit":{"mode":"analyze","name":"x.csv","body":"n\n3\n","nonce":"test-local-123","goal":"统计"}}`, 200)
	if strings.Contains(job, "body") || strings.Contains(job, ep.Token) {
		t.Fatal("input or token in response")
	}
	call("/v1", "", session.Session, `{"op":"download","id":"outside"}`, 404)
	call("/v1", "", session.Session, `{"op":"watch"}`, 200)
}
