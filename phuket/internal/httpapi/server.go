// Package httpapi serves the user's local UI. Command authority comes from
// an owner-only local file or a single-use ticket redeemed by that UI.
package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sync"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/engine"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/local"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
)

const Version = "0.1.0-m1"

type Endpoint struct {
	Address string `json:"address"`
	Token   string `json:"token"`
}
type Request struct {
	Op      string          `json:"op"`
	ID      string          `json:"id,omitempty"`
	After   int64           `json:"after,omitempty"`
	Submit  *task.Request   `json:"submit,omitempty"`
	Control *engine.Control `json:"control,omitempty"`
}
type Server struct {
	store    *local.Store
	engine   *engine.Engine
	endpoint Endpoint
	assets   http.Handler
	close    func()
	mu       sync.Mutex
	tickets  map[string]time.Time
	sessions map[string]time.Time
}

func New(s *local.Store, e *engine.Engine, endpoint Endpoint, assets http.Handler, stop func()) *Server {
	return &Server{store: s, engine: e, endpoint: endpoint, assets: assets, close: stop,
		tickets: map[string]time.Time{}, sessions: map[string]time.Time{}}
}
func (s *Server) Ticket() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.tickets) >= 64 {
		s.tickets = map[string]time.Time{}
	}
	id := task.ID()
	s.tickets[id] = time.Now().Add(time.Minute)
	return id
}

func (s *Server) exchange(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	expiry, ok := s.tickets[id]
	delete(s.tickets, id)
	if !ok || time.Now().After(expiry) {
		return ""
	}
	for key, until := range s.sessions {
		if time.Now().After(until) {
			delete(s.sessions, key)
		}
	}
	if len(s.sessions) >= 128 {
		return ""
	}
	key := task.ID() + task.ID()
	s.sessions[key] = time.Now().Add(12 * time.Hour)
	return key
}
func (s *Server) valid(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.sessions[token]
	return ok && time.Now().Before(until)
}

func out(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}
func fail(w http.ResponseWriter, status int, message string) {
	out(w, status, map[string]string{"error": message})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; object-src 'none'")
	if r.Host != s.endpoint.Address || r.URL.RawQuery != "" ||
		(r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+s.endpoint.Address) {
		fail(w, 403, "来源不受信任")
		return
	}
	if r.Method == "GET" {
		if s.assets != nil && (r.URL.Path == "/" || r.URL.Path == "/app.js" || r.URL.Path == "/style.css" || r.URL.Path == "/mark.svg") {
			s.assets.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Method != "POST" || media != "application/json" {
		fail(w, 400, "仅支持 JSON 请求")
		return
	}
	token := r.Header.Get("X-Phuket-Session")
	if r.URL.Path == "/session" {
		session := s.exchange(token)
		if session == "" {
			fail(w, 403, "入口已失效，请从本机重新打开")
			return
		}
		out(w, 200, map[string]string{"session": session})
		return
	}
	owner := token != "" && subtle.ConstantTimeCompare([]byte(s.endpoint.Token), []byte(token)) == 1
	if r.URL.Path != "/v1" || (!owner && !s.valid(token)) {
		fail(w, 403, "请通过本机入口重新打开")
		return
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	d.DisallowUnknownFields()
	var req Request
	if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF || req.After < 0 {
		fail(w, 400, "请求内容或大小不符合要求")
		return
	}
	var result any
	switch req.Op {
	case "ticket", "stop":
		if !owner {
			fail(w, 403, "需要本机命令行权限")
			return
		}
		if req.Op == "ticket" {
			out(w, 200, map[string]string{"ticket": s.Ticket()})
			return
		}
		out(w, 200, map[string]bool{"stopping": true})
		if s.close != nil {
			s.close()
		}
		return
	case "state":
		tasks, err := s.store.List()
		if err != nil {
			fail(w, 500, "无法读取任务列表")
			return
		}
		out(w, 200, map[string]any{"version": Version, "device": s.store.Device(), "provider": s.engine.Provider(), "tasks": tasks})
		return
	case "submit":
		if req.Submit == nil {
			fail(w, 400, "缺少任务")
			return
		}
		result, err = s.engine.Submit(*req.Submit)
	case "control":
		if req.Control == nil {
			fail(w, 400, "缺少操作")
			return
		}
		result, err = s.engine.Control(*req.Control)
	case "task":
		result, err = s.store.Get(req.ID)
	case "history":
		result, err = s.store.Events(req.ID, req.After)
	case "watch":
		changed := s.engine.Changed()
		rows, e := s.store.Events(req.ID, req.After)
		if e == nil && len(rows) == 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(18 * time.Second):
			case <-changed:
				rows, e = s.store.Events(req.ID, req.After)
			}
		}
		result, err = rows, e
	case "download":
		var name, body string
		name, body, err = s.store.Download(req.ID)
		result = map[string]string{"name": name, "body": body}
	default:
		fail(w, 400, "未知操作")
		return
	}
	if err != nil {
		switch {
		case errors.Is(err, local.ErrMissing):
			fail(w, 404, err.Error())
		case errors.Is(err, local.ErrConflict), errors.Is(err, local.ErrChanged):
			fail(w, 409, err.Error())
		case req.Op == "control" || req.Op == "submit":
			fail(w, 422, err.Error())
		default:
			fail(w, 500, "本机操作失败，请核对文件和磁盘状态")
		}
		return
	}
	out(w, 200, result)
}
