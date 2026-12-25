// Command testserver is a small MCP server for trying out the monitor UI:
//
//	go run ./testserver
//
// Run it from the mcpclient-monitor project, then connect the monitor with
// transport STDIO, command "go", args "run ./testserver".
package main

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	server := mcp.NewServer(&mcp.Implementation{Name: "testserver", Version: "0.1.0"}, nil)

	// echo returns the message it is given.
	mcp.AddTool(server, &mcp.Tool{
		Name:        "echo",
		Description: "Echo the message back.",
	}, func(_ context.Context, req *mcp.CallToolRequest, args struct {
		Message string `json:"message"`
	}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "echo: " + args.Message}},
		}, map[string]any{"echo": args.Message}, nil
	})

	// add adds two numbers.
	mcp.AddTool(server, &mcp.Tool{
		Name:        "add",
		Description: "Add two numbers.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, args struct {
		A float64 `json:"a"`
		B float64 `json:"b"`
	}) (*mcp.CallToolResult, any, error) {
		sum := args.A + args.B
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%g", sum)}},
		}, map[string]any{"sum": sum}, nil
	})

	// flag reports the boolean it is given, to test false-valued arguments.
	mcp.AddTool(server, &mcp.Tool{
		Name:        "flag",
		Title:       "Set a flag",
		Description: "Echo a boolean argument back.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, args struct {
		Value bool `json:"value"`
	}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("value=%v", args.Value)}},
		}, map[string]any{"value": args.Value}, nil
	})

	// bonusOn tracks whether the dynamic bonus tool is registered.
	var bonusOn atomic.Bool

	// toggle_tool flips the bonus tool on and off. Both AddTool and
	// RemoveTools automatically send notifications/tools/list_changed to
	// connected clients, so the monitor UI's tool list refreshes on its own
	// (watch the Log pane for "server: tool list changed").
	mcp.AddTool(server, &mcp.Tool{
		Name:        "toggle_tool",
		Description: "Toggle the bonus tool on/off; the client is notified via tools/list_changed.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		if bonusOn.CompareAndSwap(true, false) {
			server.RemoveTools("bonus_tool")
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "bonus_tool removed; the tool list changed notification was sent."}},
			}, map[string]any{"bonusTool": false}, nil
		}
		bonusOn.Store(true)
		mcp.AddTool(server, &mcp.Tool{
			Name:        "bonus_tool",
			Description: "A dynamic tool, registered by toggle_tool.",
		}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "hello from the dynamic bonus tool"}},
			}, map[string]any{"dynamic": true}, nil
		})
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "bonus_tool added; the tool list changed notification was sent."}},
		}, map[string]any{"bonusTool": true}, nil
	})

	server.AddResource(&mcp.Resource{
		URI:         "test://greeting",
		Name:        "greeting",
		Description: "A friendly greeting.",
		MIMEType:    "text/plain",
	}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{{
				URI:      "test://greeting",
				MIMEType: "text/plain",
				Text:     "Hello from the test server!",
			}},
		}, nil
	})

	server.AddPrompt(&mcp.Prompt{
		Name:        "greet",
		Description: "Greet someone by name.",
		Arguments: []*mcp.PromptArgument{{
			Name:        "name",
			Description: "the name of the person to greet",
			Required:    true,
		}},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{
			Description: "A greeting",
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: "Please greet " + req.Params.Arguments["name"] + " warmly."},
			}},
		}, nil
	})

	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		panic(err)
	}
}
