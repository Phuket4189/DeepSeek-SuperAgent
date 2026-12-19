package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

//go:embed web/*
var web embed.FS
var publicOps = map[string]bool{"submit": true, "state": true, "task": true, "cancel": true,
	"artifact": true, "memory": true, "forget": true, "archive": true, "rename": true, "pause": true, "resume": true, "retry": true, "evidence": true,
	"files": true, "copy": true, "reuse": true, "recipes": true, "replay": true,
	"save_recipe": true, "archive_recipe": true, "feedback": true, "note": true, "stats": true, "watch": true, "decide": true, "sense_mode": true}

func (a *agent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; connect-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; frame-ancestors 'none'; form-action 'none'")
	origin := r.Header.Get("Origin")
	if r.Host != a.addr || (origin != "" && origin != "http://"+a.addr) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method == "GET" {
		file, ok := map[string]string{"/": "index.html", "/app.js": "app.js", "/watch.js": "watch.js", "/flow.js": "flow.js", "/catalog.js": "catalog.js", "/style.css": "style.css", "/logo.svg": "logo.svg"}[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		body, err := web.ReadFile("web/" + file)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if file == "index.html" {
			body = bytes.ReplaceAll(body, []byte("{{SESSION}}"), []byte(a.token))
		}
		t := map[string]string{"index.html": "text/html", "app.js": "text/javascript", "watch.js": "text/javascript", "flow.js": "text/javascript", "catalog.js": "text/javascript", "style.css": "text/css", "logo.svg": "image/svg+xml"}[file]
		h.Set("Content-Type", t+"; charset=utf-8")
		_, _ = w.Write(body)
		return
	}
	if r.Method != "POST" || r.URL.Path != "/rpc" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("X-SuperAgent")), []byte(a.token)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	var req struct {
		Op   string
		Data json.RawMessage
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req) != nil || !publicOps[req.Op] || len(req.Data) == 0 {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(Object{"error": "不支持的请求"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 16*time.Second)
	defer cancel()
	var result json.RawMessage
	if err := a.call(ctx, req.Op, req.Data, &result); err != nil {
		var problem rpcError
		if errors.As(err, &problem) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(Object{"error": problem.text})
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(Object{"error": offline.Error()})
		}
		return
	}
	_, _ = w.Write(result)
}
