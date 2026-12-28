package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestHeadersOnAllRequests checks that custom headers configured on Connect
// are sent with every HTTP request the SDK makes, including tools/call.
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
