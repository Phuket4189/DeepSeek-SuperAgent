// Package portal exposes only the local endpoint. No HTTP request can enroll
// a device, change grants, read a local path or choose an executable.
package portal

import (
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sync"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/fleet"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/link"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

//go:embed assets/*
var assets embed.FS

type address struct {
	Address string `json:"address"`
	Owner   string `json:"owner"`
}
type portal struct {
	s                 *fleet.Store
	actor             *link.Actor
	ep                address
	stop              func()
	mu                sync.Mutex
	tickets, sessions map[string]time.Time
}

func newPortal(s *fleet.Store, a *link.Actor, host string, cancel func()) *portal {
	return &portal{s: s, actor: a, ep: address{host, task.ID() + task.ID()}, stop: cancel,
		tickets: map[string]time.Time{}, sessions: map[string]time.Time{}}
}
func (p *portal) mint() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for k, expires := range p.tickets {
		if now.After(expires) {
			delete(p.tickets, k)
		}
	}
	if len(p.tickets) >= 64 {
		return ""
	}
	ticket := task.ID()
	p.tickets[ticket] = now.Add(time.Minute)
	return ticket
}
func (p *portal) exchange(ticket string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	until, ok := p.tickets[ticket]
	delete(p.tickets, ticket)
	if !ok || !now.Before(until) {
		return ""
	}
	for k, expires := range p.sessions {
		if now.After(expires) {
			delete(p.sessions, k)
		}
	}
	if len(p.sessions) >= 64 {
		return ""
	}
	id := task.ID() + task.ID()
	p.sessions[id] = now.Add(8 * time.Hour)
	return id
}
func (p *portal) valid(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	until, ok := p.sessions[id]
	return ok && time.Now().Before(until)
}
func write(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, code int, note string) {
	write(w, code, map[string]string{"error": note})
}

var files = map[string]string{
	"/": "index.html", "/app.js": "app.js", "/style.css": "style.css", "/mark.svg": "mark.svg",
}
var mimeTypes = map[string]string{
	"/": "text/html; charset=utf-8", "/app.js": "application/javascript; charset=utf-8", "/style.css": "text/css; charset=utf-8", "/mark.svg": "image/svg+xml",
}

func (p *portal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; connect-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	origin := r.Header.Get("Origin")
	if r.Host != p.ep.Address || r.URL.RawQuery != "" || origin != "" && origin != "http://"+p.ep.Address {
		fail(w, 403, "仅允许本机入口")
		return
	}
	if r.Method == "GET" {
		name, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		data, err := assets.ReadFile("assets/" + name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", mimeTypes[r.URL.Path])
		_, _ = w.Write(data)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.Method != "POST" {
		fail(w, 400, "请使用 JSON")
		return
	}
	token := r.Header.Get("X-Phuket-Local")
	switch r.URL.Path {
	case "/ticket", "/stop":
		if subtle.ConstantTimeCompare([]byte(token), []byte(p.ep.Owner)) != 1 {
			fail(w, 403, "需要本机命令行权限")
			return
		}
		if r.URL.Path == "/stop" {
			write(w, 200, map[string]bool{"stopping": true})
			p.stop()
			return
		}
		ticket := p.mint()
		if ticket == "" {
			fail(w, 429, "请稍后重新打开")
			return
		}
		write(w, 200, map[string]string{"ticket": ticket})
		return
	case "/session":
		key := p.exchange(token)
		if key == "" {
			fail(w, 403, "入口已失效，请从本机重新打开")
			return
		}
		write(w, 200, map[string]string{"session": key})
		return
	case "/v1":
		if !p.valid(token) {
			fail(w, 403, "本机会话已过期")
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 768<<10))
	d.DisallowUnknownFields()
	var q request
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, "输入不符合约定")
		return
	}
	result, err := p.handle(q)
	if err != nil {
		switch {
		case errors.Is(err, fleet.ErrStale), errors.Is(err, fleet.ErrDenied), errors.Is(err, fleet.ErrNoRoster):
			fail(w, 409, err.Error())
		default:
			fail(w, 422, "请检查文件名、大小、输入内容、操作和版本。请勿提交凭据。")
		}
		return
	}
	write(w, 200, result)
}

type request struct {
	Op          string           `json:"op"`
	ID          string           `json:"id"`
	Revision    uint64           `json:"revision"`
	Action      string           `json:"action"`
	Goal        string           `json:"goal"`
	Filename    string           `json:"filename"`
	Body        string           `json:"body"`
	Tool        string           `json:"tool"`
	Platform    string           `json:"platform"`
	Paused      bool             `json:"paused"`
	PreferOther bool             `json:"prefer_other"`
	Audience    []*wire.Audience `json:"audience"`
}

func (p *portal) handle(q request) (any, error) {
	switch q.Op {
	case "state":
		status, err := p.s.Status()
		status.Warning = p.actor.Warning()
		return status, err
	case "view":
		return p.s.View(q.ID)
	case "submit":
		if q.Audience == nil || q.ID == "" {
			return nil, fleet.ErrInvalid
		}
		in := &wire.Input{Goal: q.Goal, Filename: q.Filename, Body: []byte(q.Body), Sha256: task.SHA(q.Body), Tool: q.Tool, TargetOs: q.Platform, PreferOther: q.PreferOther}
		id, err := p.s.Submit(q.ID, in, q.Paused, q.Audience)
		if err == nil {
			p.actor.Poke()
		}
		return map[string]any{"task": id, "local": true}, err
	case "control":
		id, err := p.s.Control(q.ID, q.Revision, q.Action)
		if err == nil {
			p.actor.Poke()
		}
		return map[string]any{"command": id, "local": true}, err
	}
	return nil, fleet.ErrInvalid
}
