package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestHeadersOnAllRequests checks that custom headers configured on Connect
// are sent with every HTTP request the SDK makes, including tools/call.
// TestHeaderCasePreserved checks the raw wire bytes: a header typed as
// "region_id" must be sent as "region_id", not canonicalized to "Region_id".
// (A Go test server cannot verify this: it canonicalizes header names when
// parsing the request, so the raw bytes are read instead.)
func TestHeaderCasePreserved(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	rawCh := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			close(rawCh)
			return
		}
		defer c.Close()
		var buf []byte
		chunk := make([]byte, 4096)
		for {
			n, err := c.Read(chunk)
			buf = append(buf, chunk[:n]...)
			if bytes.Contains(buf, []byte("\r\n\r\n")) || err != nil {
				break
			}
		}
		rawCh <- string(buf)
		// Minimal response so the client does not hang.
		_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"))
	}()

	client := headerClient(map[string]string{"region_id": "region_001"}, nil)
	req, err := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/mcp", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()

	raw, ok := <-rawCh
	if !ok {
		t.Fatal("no request captured")
	}
	if !strings.Contains(raw, "region_id: region_001\r\n") {
		t.Errorf("raw request does not contain the exact-case header:\n%s", raw)
	}
	if strings.Contains(raw, "Region_id") {
		t.Errorf("header name was canonicalized on the wire:\n%s", raw)
	}
}

func TestHeadersOnAllRequestsSSE(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]http.Header{} // jsonrpc method -> request headers

	server := mcp.NewServer(&mcp.Implementation{Name: "hdrtest-sse", Version: "0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "ping", Description: "pong"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
	})

	handler := mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return server }, nil)
	rec := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			r.Body = io.NopCloser(bytes.NewReader(body))
			var msg struct {
				Method string `json:"method"`
			}
			_ = json.Unmarshal(body, &msg)
			if msg.Method != "" {
				mu.Lock()
				seen[msg.Method] = r.Header.Clone()
				mu.Unlock()
			}
		}
		handler.ServeHTTP(w, r)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = http.Serve(ln, rec) }()
	url := "http://" + ln.Addr().String()

	m := newMcp()
	if _, err := m.Connect(context.Background(), ConnectConfig{
		Transport: TransportSSE,
		URL:       url,
		Headers:   map[string]string{"X-Custom-Token": "secret123"},
	}); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer m.Disconnect()

	if _, err := m.CallTool(context.Background(), "ping", ""); err != nil {
		t.Fatalf("call tool: %v", err)
	}

	for _, method := range []string{"initialize", "tools/call"} {
		mu.Lock()
		h := seen[method]
		mu.Unlock()
		if h == nil {
			t.Errorf("%s: no request recorded", method)
			continue
		}
		if got := h.Get("X-Custom-Token"); got != "secret123" {
			t.Errorf("%s: X-Custom-Token = %q, want %q", method, got, "secret123")
		} else {
			t.Logf("%s: header present", method)
		}
	}
}

func TestHeadersOnAllRequests(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]http.Header{} // jsonrpc method -> request headers

	server := mcp.NewServer(&mcp.Implementation{Name: "hdrtest", Version: "0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "ping", Description: "pong"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
	})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	rec := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		r.Body = io.NopCloser(bytes.NewReader(body))
		var msg struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &msg)
		if msg.Method != "" {
			mu.Lock()
			seen[msg.Method] = r.Header.Clone()
			mu.Unlock()
		}
		handler.ServeHTTP(w, r)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = http.Serve(ln, rec) }()
	url := "http://" + ln.Addr().String() + "/mcp"

	m := newMcp()
	if _, err := m.Connect(context.Background(), ConnectConfig{
		Transport: TransportHTTP,
		URL:       url,
		Headers:   map[string]string{"X-Custom-Token": "secret123"},
	}); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer m.Disconnect()

	if _, err := m.ListTools(context.Background()); err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if _, err := m.CallTool(context.Background(), "ping", ""); err != nil {
		t.Fatalf("call tool: %v", err)
	}

	for _, method := range []string{"initialize", "tools/list", "tools/call"} {
		mu.Lock()
		h := seen[method]
		mu.Unlock()
		if h == nil {
			t.Errorf("%s: no request recorded", method)
			continue
		}
		if got := h.Get("X-Custom-Token"); got != "secret123" {
			t.Errorf("%s: X-Custom-Token = %q, want %q", method, got, "secret123")
		} else {
			t.Logf("%s: header present", method)
		}
	}
}
