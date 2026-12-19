package portal

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/fleet"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/link"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/pair"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

func TestOwnerBrowserAndAudienceBoundaries(t *testing.T) {
	me, err := pair.Create(filepath.Join(t.TempDir(), "trial"), "fixture", "127.0.0.1:42100", []string{"hash"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := fleet.Open(me)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	req, err := s.Next(&wire.Capability{Os: "linux", Arch: "amd64", Cores: 2, Tools: []string{"hash"}})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := s.Exchange(me.Card.ID, me.Card.DER, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Apply(req, answer, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	stopped := false
	host := "127.0.0.1:41200"
	p := newPortal(s, link.New(s), host, func() { stopped = true })
	post := func(path, origin, key, body string, expected int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "http://"+host+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Phuket-Local", key)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != expected || strings.Contains(w.Body.String(), p.ep.Owner) {
			t.Fatalf("bad response %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	ticket := p.mint()
	var reply struct{ Session string }
	if err = json.Unmarshal([]byte(post("/session", "", ticket, "{}", 200)), &reply); err != nil || reply.Session == "" {
		t.Fatal("session")
	}
	post("/session", "", ticket, "{}", 403)
	key := reply.Session
	post("/stop", "", key, "{}", 403)
	post("/ticket", "", key, "{}", 403)
	post("/v1", "https://unrelated.invalid", key, "{}", 403)
	post("/v1", "", "", `{"op":"state"}`, 403)
	post("/v1", "", key, `{"op":"state","path":"bad"}`, 400)
	post("/v1", "", key, `{"op":"revoke"}`, 422)
	post("/v1", "", key, `{"op":"state"}`, 200)
	sub := request{Op: "submit", ID: task.ID(), Goal: "verify", Filename: "test.txt", Tool: "hash", Body: "synthetic marker"}
	b, _ := json.Marshal(sub)
	post("/v1", "", key, string(b), 422)
	sub.Audience = []*wire.Audience{answer.Members[0].Audience}
	b, _ = json.Marshal(sub)
	post("/v1", "", key, string(b), 200)
	if strings.Contains(post("/v1", "", key, `{"op":"state"}`, 200), sub.Body) {
		t.Fatal("raw input exposed")
	}
	for path := range files {
		r := httptest.NewRequest("GET", "http://"+host+path, nil)
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		if w.Code != 200 || w.Header().Get("Content-Security-Policy") == "" || w.Body.Len() == 0 {
			t.Fatal("asset", path)
		}
	}
	if stopped {
		t.Fatal("browser stopped service")
	}
	post("/stop", "", p.ep.Owner, "{}", 200)
	if !stopped {
		t.Fatal("owner unable to stop")
	}
}
