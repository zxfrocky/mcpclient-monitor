package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// newWatchTestServer builds a fresh streamable HTTP MCP server with one echo
// tool and serves it on addr (":0" picks a free port). Each call is a new
// server process state: a client session from an earlier call is unknown to
// the next one, exactly like a server restart.
func newWatchTestServer(t *testing.T, addr string) (net.Listener, *http.Server) {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "watch-test", Version: "0.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "echo"}, func(_ context.Context, _ *mcp.CallToolRequest, args struct {
		Message string `json:"message"`
	}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "echo: " + args.Message}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	return ln, srv
}

// TestWatchReconnectsAfterServerRestart verifies the watch loop: when the
// server restarts (old session invalid, subscriptions/listen stream gone),
// the monitor detects the failure and reconnects on its own, leaving a
// working session behind. Runs once with the tools/list probe enabled and
// once with it off (the default): the transport's own failure signals must
// catch a restart even without probing.
func TestWatchReconnectsAfterServerRestart(t *testing.T) {
	for _, probeSec := range []int{1, 0} {
		t.Run(fmt.Sprintf("probe=%ds", probeSec), func(t *testing.T) {
			watchReconnectAfterRestart(t, probeSec)
		})
	}
}

func watchReconnectAfterRestart(t *testing.T, probeSec int) {
	// Tighten the watch timings for the test; restore them after.
	oldMin, oldMax, oldStable := watchMinBackoff, watchMaxBackoff, watchStableFor
	watchMinBackoff = 100 * time.Millisecond
	watchMaxBackoff = 400 * time.Millisecond
	watchStableFor = time.Second
	defer func() {
		watchMinBackoff, watchMaxBackoff, watchStableFor = oldMin, oldMax, oldStable
	}()

	ln, srv := newWatchTestServer(t, "127.0.0.1:0")
	addr := ln.Addr().String()
	url := "http://" + addr + "/mcp"

	m := newMcp()
	info, err := m.Connect(context.Background(), ConnectConfig{
		Transport:        TransportHTTP,
		URL:              url,
		Headers:          map[string]string{"region_id": "region_001"},
		ProbeIntervalSec: probeSec,
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer m.Disconnect()
	if _, err := m.CallTool(context.Background(), "echo", `{"message":"hi"}`); err != nil {
		t.Fatalf("call tool before restart: %v", err)
	}

	// Restart the server: same address, fresh process state.
	_ = srv.Close()
	_ = ln.Close()
	ln2, srv2 := newWatchTestServer(t, addr)
	defer srv2.Close()
	defer ln2.Close()

	// The watch loop must notice and reconnect by itself. Status() returns a
	// fresh *ServerInfo per session, so a new pointer means a new session
	// (ConnectedAt only has second granularity and can match across a fast
	// reconnect).
	deadline := time.Now().Add(20 * time.Second)
	for {
		cur := m.Status()
		if cur != nil && cur != info {
			break // a new session
		}
		if time.Now().After(deadline) {
			t.Fatal("watch loop did not reconnect within 20s of the server restart")
		}
		time.Sleep(100 * time.Millisecond)
	}

	// The new session must actually work.
	if _, err := m.CallTool(context.Background(), "echo", `{"message":"again"}`); err != nil {
		t.Fatalf("call tool after reconnect: %v", err)
	}
}
