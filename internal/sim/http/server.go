// Package http 是 HTTP 轮询驱动的演示服务端：一台虚构网关的状态接口。
//
// 它实现的形状与 examples/http.json 对应：
//
//	GET /api/v1/status  →  {"data":{"env":{"temp":…,"hum":…},"lines":[{"count":…}],"running":true}}
//	GET /cgi-bin/read.cgi?dev=1 → "U=…&Ep=…"
//
// 用途是让示例配置在没有真实对端时能跑起来。**它不代表任何真实产品的接口
// 形状**——对接真实系统时以对方的接口文档为准。
package http

import (
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Server 是演示服务端。
type Server struct {
	ln  *net.TCPListener
	srv *http.Server

	mu      sync.Mutex
	counter float64
	written float64
}

// NewServer 在 addr 上监听。addr 为 "127.0.0.1:0" 自动分配端口。
func NewServer(addr string) (*Server, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	tcp, ok := ln.(*net.TCPListener)
	if !ok {
		_ = ln.Close()
		return nil, fmt.Errorf("http sim: listen returned %T", ln)
	}
	s := &Server{ln: tcp}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/status", s.status)
	mux.HandleFunc("/cgi-bin/read.cgi", s.cgi)
	mux.HandleFunc("/api/v1/write", s.write)
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// Addr 返回实际监听地址。
func (s *Server) Addr() string { return s.ln.Addr().String() }

// URL 返回可直接填进 transport.address 的基地址。
func (s *Server) URL() string { return "http://" + s.Addr() }

// Close 关闭监听。
func (s *Server) Close() error { return s.srv.Close() }

// Written 返回最近一次写入的值（测试用）。
func (s *Server) Written() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.written
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.counter += 0.5
	temp := 20 + 5*math.Sin(s.counter/10)
	hum := 55 + 10*math.Cos(s.counter/13)
	count := int64(s.counter)
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data": map[string]any{
			"env":     map[string]any{"temp": math.Round(temp*10) / 10, "hum": math.Round(hum*10) / 10},
			"lines":   []map[string]any{{"count": count}, {"count": count / 2}},
			"running": true,
		},
	})
}

func (s *Server) cgi(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	voltage := 220 + 3*math.Sin(s.counter/7)
	energy := 12345.678 + s.counter*0.001
	s.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; charset=ascii")
	fmt.Fprintf(w, "U=%.1f&Ep=%.3f&status=ok", voltage, energy)
}

// write 接受示例配置里的写请求（JSON 正文或查询串里的 value）。
func (s *Server) write(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Value *float64 `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err == nil && body.Value != nil {
		s.mu.Lock()
		s.written = *body.Value
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
		return
	}
	if v := r.URL.Query().Get("value"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			s.mu.Lock()
			s.written = f
			s.mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
	}
	w.WriteHeader(http.StatusBadRequest)
	_, _ = w.Write([]byte(`{"error":"value required"}`))
}
