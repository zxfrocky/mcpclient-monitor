package main

import (
	"context"
	"net"
	"net/http"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestToolListChangedNotificationHTTP is the streamable-HTTP version of the
// check above: the notification must reach ToolListChangedHandler over HTTP
// too (the go-sdk delivers server-initiated notifications on the standalone
// SSE GET stream), and the refreshed tools/list must reflect the change.
func TestToolListChangedNotificationHTTP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	server := mcp.NewServer(&mcp.Implementation{Name: "notify-http", Version: "0.0.0"}, nil)
	var bonusOn atomic.Bool
	mcp.AddTool(server, &mcp.Tool{Name: "toggle_tool", Description: "toggle"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		on := bonusOn.Swap(!bonusOn.Load())
		if on {
			server.RemoveTools("bonus_tool")
		} else {
			mcp.AddTool(server, &mcp.Tool{Name: "bonus_tool", Description: "bonus"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "bonus"}}}, nil, nil
			})
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "toggled"}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = http.Serve(ln, handler) }()

	changed := make(chan struct{}, 4)
	client := mcp.NewClient(&mcp.Implementation{Name: "notify-check-http", Version: "0.0.0"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed <- struct{}{} },
	})
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   "http://" + ln.Addr().String() + "/mcp",
		HTTPClient: headerClient(map[string]string{"region_id": "region_001"}, nil),
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "toggle_tool"}); err != nil {
		t.Fatalf("call toggle_tool: %v", err)
	}
	select {
	case <-changed:
	case <-time.After(15 * time.Second):
		t.Fatal("no tools/list_changed notification over streamable HTTP within 15s")
	}
	hasBonus := false
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}
		if tool.Name == "bonus_tool" {
			hasBonus = true
		}
	}
	if !hasBonus {
		t.Fatal("bonus_tool missing from the refreshed tool list")
	}
}

// TestToolListChangedNotification verifies the notification chain the monitor
// UI relies on: the testserver's toggle_tool fires
// notifications/tools/list_changed, and the go-sdk client delivers it to
// ToolListChangedHandler (which the monitor wires to its toolsChanged event).
func TestToolListChangedNotification(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	changed := make(chan struct{}, 4)
	client := mcp.NewClient(&mcp.Implementation{Name: "notify-check", Version: "0.0.0"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed <- struct{}{} },
	})
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: exec.Command("go", "run", "./testserver")}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer session.Close()

	// Turning the bonus tool on must reach the handler.
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "toggle_tool"}); err != nil {
		t.Fatalf("call toggle_tool: %v", err)
	}
	select {
	case <-changed:
	case <-time.After(15 * time.Second):
		t.Fatal("no tools/list_changed notification within 15s of adding bonus_tool")
	}

	// The refreshed list must contain the new tool.
	hasBonus := false
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}
		if tool.Name == "bonus_tool" {
			hasBonus = true
		}
	}
	if !hasBonus {
		t.Fatal("bonus_tool missing from the refreshed tool list")
	}

	// Turning it off must notify again, and the tool must be gone.
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "toggle_tool"}); err != nil {
		t.Fatalf("call toggle_tool (off): %v", err)
	}
	select {
	case <-changed:
	case <-time.After(15 * time.Second):
		t.Fatal("no tools/list_changed notification within 15s of removing bonus_tool")
	}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			t.Fatalf("list tools (off): %v", err)
		}
		if tool.Name == "bonus_tool" {
			t.Fatal("bonus_tool still listed after removal")
		}
	}
}
