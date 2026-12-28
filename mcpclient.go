package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TransportKind selects how the client reaches the server.
type TransportKind string

const (
	// TransportStdio runs a local command and talks over stdin/stdout.
	TransportStdio TransportKind = "stdio"
	// TransportHTTP connects to a streamable HTTP endpoint.
	TransportHTTP TransportKind = "http"
	// TransportSSE connects to a legacy HTTP SSE endpoint.
	TransportSSE TransportKind = "sse"
)

// ConnectConfig describes one connection attempt.
type ConnectConfig struct {
	// Transport selects stdio, http or sse.
	Transport TransportKind `json:"transport"`
	// Command is the executable to run for the stdio transport.
	Command string `json:"command,omitempty"`
	// Args are the arguments passed to Command.
	Args []string `json:"args,omitempty"`
	// Env holds extra KEY=VALUE variables for the stdio transport.
	Env []string `json:"env,omitempty"`
	// URL is the server endpoint for the http and sse transports.
	URL string `json:"url,omitempty"`
	// Headers are extra HTTP headers for the http and sse transports.
	Headers map[string]string `json:"headers,omitempty"`
	// ProbeIntervalSec is how often, in seconds, to probe a quiet session
	// with tools/list as a liveness check while connected. 0 (the default)
	// disables the probe: connection loss is then detected only by the
	// transport's own failure signals, which can be slower and can miss a
	// silently dropped subscriptions/listen stream.
	ProbeIntervalSec int `json:"probeIntervalSec,omitempty"`
}

// ServerInfo describes the connected server.
type ServerInfo struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	ProtocolVersion string `json:"protocolVersion"`
	Instructions    string `json:"instructions,omitempty"`
	Transport       string `json:"transport"`
	ConnectedAt     string `json:"connectedAt"`
}

// ToolInfo is a tool offered by the server.
type ToolInfo struct {
	Name        string         `json:"name"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema,omitempty"`
}

// ContentBlock is one content item of a tool result or prompt message.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	URI      string `json:"uri,omitempty"`
	Data     string `json:"data,omitempty"` // base64, for image/audio
}

// CallResult is the outcome of one tool call.
type CallResult struct {
	ToolName   string         `json:"toolName"`
	IsError    bool           `json:"isError"`
	Content    []ContentBlock `json:"content"`
	Structured any            `json:"structured,omitempty"`
	DurationMS int64          `json:"durationMs"`
	Raw        string         `json:"raw"`
}

// ResourceInfo is a resource offered by the server.
type ResourceInfo struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MimeType    string `json:"mimeType,omitempty"`
}

// ResourceContent is the content of one read resource.
type ResourceContent struct {
	URI      string `json:"uri"`
	MimeType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"` // base64
}

// ReadResourceResult is the outcome of reading a resource.
type ReadResourceResult struct {
	Contents []ResourceContent `json:"contents"`
}

// PromptArgInfo describes one argument of a prompt.
type PromptArgInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required"`
}

// PromptInfo is a prompt offered by the server.
type PromptInfo struct {
	Name        string          `json:"name"`
	Title       string          `json:"title,omitempty"`
	Description string          `json:"description,omitempty"`
	Arguments   []PromptArgInfo `json:"arguments,omitempty"`
}

// PromptMessage is one message of a rendered prompt.
type PromptMessage struct {
	Role    string       `json:"role"`
	Content ContentBlock `json:"content"`
}

// Events sent to the page when the connection changes on its own.
var (
	// ToolsChanged is emitted when the server notifies tools/list changed.
	ToolsChanged = mygo.NewEvent[struct{}]("toolsChanged")
	// ResourcesChanged is emitted when the server notifies resources changed.
	ResourcesChanged = mygo.NewEvent[struct{}]("resourcesChanged")
	// PromptsChanged is emitted when the server notifies prompts changed.
	PromptsChanged = mygo.NewEvent[struct{}]("promptsChanged")
	// ServerLog is emitted for logging/message notifications.
	ServerLog = mygo.NewEvent[string]("serverLog")
	// StatusChanged is emitted when the connection changes on its own: the
	// watch loop reconnected after the server went away, or gave up (stdio).
	// The payload is the new server info, or nil when there is no session.
	StatusChanged = mygo.NewEvent[*ServerInfo]("statusChanged")
)

// Watch loop tuning: how long a probe request and a reconnect handshake may
// take, and the reconnect backoff bounds. The backoff resets once a session
// has stayed up this long. The probe interval itself is per connection
// (ConnectConfig.ProbeIntervalSec). Variables (not constants) so tests can
// tighten them.
var (
	watchProbeTimeout = 10 * time.Second
	watchDialTimeout  = 30 * time.Second
	watchMinBackoff   = time.Second
	watchMaxBackoff   = 15 * time.Second
	watchStableFor    = 30 * time.Second
)

// Mcp is the MCP client service the page calls.
type Mcp struct {
	mu         sync.Mutex
	session    *mcp.ClientSession
	info       *ServerInfo
	cfg        *ConnectConfig // config of the current session, for reconnects
	gen        int            // session generation; bumped on every change
	connecting bool
	window     *mygo.Window
}

func newMcp() *Mcp {
	return &Mcp{}
}

// headerClient wraps http.DefaultTransport to add fixed headers. When
// onListenEnd is non-nil, the response body of subscriptions/listen POSTs is
// wrapped so the caller learns when that stream ends: the SDK reports
// nothing when the server closes it or a restart kills it.
func headerClient(headers map[string]string, onListenEnd func(reason string)) *http.Client {
	return &http.Client{
		Transport: &headerRoundTripper{base: http.DefaultTransport, headers: headers, onListenEnd: onListenEnd},
	}
}

type headerRoundTripper struct {
	base        http.RoundTripper
	headers     map[string]string
	onListenEnd func(reason string)
}

// listenMarker identifies the subscriptions/listen JSON-RPC call in a
// request body. The call's params are tiny, so only small bodies are
// sniffed.
const (
	listenMarker   = `"subscriptions/listen"`
	listenSniffMax = 8 << 10
)

// RoundTrip adds the configured headers to every request. Header names are
// written exactly as configured: unlike Header.Set, which canonicalizes the
// name (region_id -> Region_id), the map entry is written directly, so the
// case the user typed is the case that goes on the wire.
//
// It also spots the subscriptions/listen POST (by peeking at the body, which
// is put back unchanged) and wraps the response body so onListenEnd fires
// when the stream ends on its own.
func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	for k, v := range h.headers {
		if canonical := http.CanonicalHeaderKey(k); canonical != k {
			// Drop the canonical spelling so the header is not sent twice.
			delete(req.Header, canonical)
		}
		req.Header[k] = []string{v}
	}
	listen := false
	if h.onListenEnd != nil && req.Method == http.MethodPost && req.Body != nil &&
		req.ContentLength >= 0 && req.ContentLength <= listenSniffMax {
		body, err := io.ReadAll(req.Body)
		if err == nil {
			req.Body = io.NopCloser(bytes.NewReader(body))
			req.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(body)), nil
			}
			listen = bytes.Contains(body, []byte(listenMarker))
		}
	}
	resp, err := h.base.RoundTrip(req)
	if err == nil && listen {
		resp.Body = &listenBody{rc: resp.Body, onEnd: h.onListenEnd}
	}
	return resp, err
}

// listenBody reports the end of a subscriptions/listen stream. A Read error
// (EOF included — the server closed the stream) is reported; a plain Close
// without a prior Read error is the client tearing the session down and
// stays silent.
type listenBody struct {
	rc       io.ReadCloser
	onEnd    func(reason string)
	reported bool
}

func (b *listenBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if err != nil && !b.reported {
		b.reported = true
		if err == io.EOF {
			b.onEnd("stream ended by server")
		} else {
			b.onEnd(err.Error())
		}
	}
	return n, err
}

func (b *listenBody) Close() error {
	b.reported = true // client-initiated teardown: not worth a log line
	return b.rc.Close()
}

// dial builds a transport from cfg and runs the MCP handshake. It touches no
// Mcp state, so both Connect and the watch loop's reconnects can call it.
func (m *Mcp) dial(ctx context.Context, cfg ConnectConfig) (*mcp.ClientSession, *ServerInfo, error) {
	var transport mcp.Transport
	// The SDK reports nothing when the subscriptions/listen stream ends on
	// its own (server shutdown or restart); watch it here so the log pane
	// shows it.
	onListenEnd := func(reason string) {
		m.emitVal(ServerLog, "subscriptions/listen error: "+reason)
	}
	switch cfg.Transport {
	case TransportStdio, "": // stdio is the default
		if cfg.Command == "" {
			return nil, nil, fmt.Errorf("stdio transport needs a command")
		}
		cmd := exec.Command(cfg.Command, cfg.Args...)
		cmd.Env = append(os.Environ(), cfg.Env...)
		// The MCP spec makes a stdio server's stderr its logging channel;
		// surface it in the log pane instead of discarding it.
		if stderr, err := cmd.StderrPipe(); err == nil {
			go func() {
				sc := bufio.NewScanner(stderr)
				for sc.Scan() {
					m.emitVal(ServerLog, "[stderr] "+sc.Text())
				}
			}()
		}
		transport = &mcp.CommandTransport{Command: cmd}
	case TransportHTTP:
		if cfg.URL == "" {
			return nil, nil, fmt.Errorf("http transport needs a URL")
		}
		transport = &mcp.StreamableClientTransport{
			Endpoint:   cfg.URL,
			HTTPClient: headerClient(cfg.Headers, onListenEnd),
		}
	case TransportSSE:
		if cfg.URL == "" {
			return nil, nil, fmt.Errorf("sse transport needs a URL")
		}
		transport = &mcp.SSEClientTransport{
			Endpoint:   cfg.URL,
			HTTPClient: headerClient(cfg.Headers, onListenEnd),
		}
	default:
		return nil, nil, fmt.Errorf("unknown transport %q", cfg.Transport)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "mcpclient-monitor", Version: "0.1.0"}, &mcp.ClientOptions{
		ToolListChangedHandler:     func(context.Context, *mcp.ToolListChangedRequest) { m.emit(ToolsChanged) },
		PromptListChangedHandler:   func(context.Context, *mcp.PromptListChangedRequest) { m.emit(PromptsChanged) },
		ResourceListChangedHandler: func(context.Context, *mcp.ResourceListChangedRequest) { m.emit(ResourcesChanged) },
		LoggingMessageHandler: func(_ context.Context, req *mcp.LoggingMessageRequest) {
			m.emitVal(ServerLog, formatLogData(req.Params.Level, req.Params.Data))
		},
	})
	// On the 2026-07-28 protocol the SDK opens the subscriptions/listen
	// stream by itself during Connect (for every list-changed handler the
	// server declared support for), so a reconnect restores subscriptions
	// with no extra work here.
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("connect: %w", err)
	}

	init := session.InitializeResult()
	info := &ServerInfo{
		ProtocolVersion: init.ProtocolVersion,
		Instructions:    init.Instructions,
		Transport:       string(cfg.Transport),
		ConnectedAt:     time.Now().Format(time.RFC3339),
	}
	if init.ServerInfo != nil {
		info.Name = init.ServerInfo.Name
		info.Version = init.ServerInfo.Version
	}
	if info.Name == "" {
		info.Name = "(unnamed server)"
	}
	if info.Transport == "" {
		info.Transport = string(TransportStdio)
	}
	return session, info, nil
}

// Connect starts a session with the server described by cfg. The handshake
// runs without the lock, so a hung server freezes only this call, not the
// rest of the service.
func (m *Mcp) Connect(ctx context.Context, cfg ConnectConfig) (*ServerInfo, error) {
	m.mu.Lock()
	if m.session != nil {
		name, version := m.info.Name, m.info.Version
		m.mu.Unlock()
		return nil, fmt.Errorf("already connected to %s %s; disconnect first", name, version)
	}
	if m.connecting {
		m.mu.Unlock()
		return nil, fmt.Errorf("a connection attempt is already in progress")
	}
	m.connecting = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.connecting = false
		m.mu.Unlock()
	}()

	session, info, err := m.dial(ctx, cfg)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.gen++ // invalidates any watch loop of an earlier session
	m.session = session
	m.info = info
	saved := cfg
	m.cfg = &saved
	m.mu.Unlock()
	go m.watch(m.gen, saved)
	return info, nil
}

// watch keeps an eye on the session with generation gen and reconnects when
// the server goes away. A server restart invalidates the session (and its
// subscriptions/listen stream): every request then fails, so the session is
// rebuilt from the saved config — Connect re-opens subscriptions/listen on
// the new session by itself. stdio servers are not respawned; the watch just
// reports the loss. The loop exits as soon as m.gen moves past gen, i.e. the
// session was disconnected or replaced by a new Connect.
func (m *Mcp) watch(gen int, cfg ConnectConfig) {
	backoff := watchMinBackoff
	for {
		m.mu.Lock()
		session := m.session
		cur := m.gen
		m.mu.Unlock()
		if cur != gen || session == nil {
			return
		}
		started := time.Now()

		// The probe interval comes from the connection config; 0 disables
		// the probe, leaving connection-failure signals as the only detector.
		var probeEvery time.Duration
		if cfg.ProbeIntervalSec > 0 {
			probeEvery = time.Duration(cfg.ProbeIntervalSec) * time.Second
		}
		reason := m.awaitFailure(session, gen, probeEvery)
		if reason == "" {
			return // superseded: disconnected or replaced
		}
		m.emitVal(ServerLog, "connection lost: "+reason)

		// Drop the dead session first so the page shows the outage and
		// calls fail fast instead of hanging on a broken session.
		m.mu.Lock()
		if m.gen == gen {
			m.session = nil
			m.info = nil
			m.cfg = nil
		}
		m.mu.Unlock()
		m.emitVal(StatusChanged, (*ServerInfo)(nil))
		// Not under the lock: Close waits for notification handlers, and
		// the handlers take the same lock to emit their events.
		_ = session.Close()

		if cfg.Transport == TransportStdio || cfg.Transport == "" {
			// A local command that exited is not respawned automatically.
			return
		}

		if time.Since(started) >= watchStableFor {
			backoff = watchMinBackoff
		}
		for {
			m.mu.Lock()
			cur := m.gen
			m.mu.Unlock()
			if cur != gen {
				return
			}
			m.emitVal(ServerLog, fmt.Sprintf("reconnecting in %s ...", backoff))
			time.Sleep(backoff)
			m.mu.Lock()
			cur = m.gen
			m.mu.Unlock()
			if cur != gen {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), watchDialTimeout)
			session2, info2, err := m.dial(ctx, cfg)
			cancel()
			if err != nil {
				m.emitVal(ServerLog, fmt.Sprintf("reconnect failed: %v", err))
				backoff = min(backoff*2, watchMaxBackoff)
				continue
			}
			m.mu.Lock()
			if m.gen != gen {
				m.mu.Unlock()
				_ = session2.Close()
				return
			}
			m.session = session2
			m.info = info2
			saved := cfg
			m.cfg = &saved
			m.mu.Unlock()
			m.emitVal(ServerLog, fmt.Sprintf("reconnected to %s %s", info2.Name, info2.Version))
			m.emitVal(StatusChanged, info2)
			break // back to watching the new session
		}
	}
}

// awaitFailure blocks until the session looks broken. With probeEvery > 0 it
// probes a quiet session with tools/list at that interval (the
// subscriptions/listen stream can end without failing the connection, and a
// refused POST does not either); with probeEvery == 0 it relies on
// session.Wait alone. It returns the failure reason, or "" when the watch
// was superseded (session replaced or disconnected).
func (m *Mcp) awaitFailure(session *mcp.ClientSession, gen int, probeEvery time.Duration) string {
	waitDone := make(chan error, 1)
	go func() { waitDone <- session.Wait() }()
	if probeEvery <= 0 {
		err := <-waitDone
		m.mu.Lock()
		cur := m.gen
		m.mu.Unlock()
		if cur != gen {
			return ""
		}
		if err == nil {
			return "connection closed by server"
		}
		return err.Error()
	}
	probe := time.NewTicker(probeEvery)
	defer probe.Stop()
	for {
		select {
		case err := <-waitDone:
			m.mu.Lock()
			cur := m.gen
			m.mu.Unlock()
			if cur != gen {
				return ""
			}
			if err == nil {
				return "connection closed by server"
			}
			return err.Error()
		case <-probe.C:
			m.mu.Lock()
			cur := m.gen
			m.mu.Unlock()
			if cur != gen {
				return ""
			}
			ctx, cancel := context.WithTimeout(context.Background(), watchProbeTimeout)
			_, err := session.ListTools(ctx, nil)
			cancel()
			if err != nil {
				return fmt.Sprintf("probe failed: %v", err)
			}
		}
	}
}

// Disconnect closes the session, if any. The lock is not held while the
// session closes: Close waits for notification handlers to finish, and the
// handlers take the same lock to emit their events.
func (m *Mcp) Disconnect() error {
	m.mu.Lock()
	session := m.session
	m.session = nil
	m.info = nil
	m.cfg = nil
	m.gen++ // stops the watch loop
	m.mu.Unlock()
	if session == nil {
		return nil
	}
	return session.Close()
}

// Status returns the connected server, or null.
func (m *Mcp) Status() *ServerInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.info
}

// ListTools returns the server's tools, following list pagination.
func (m *Mcp) ListTools(ctx context.Context) ([]ToolInfo, error) {
	m.mu.Lock()
	session := m.session
	m.mu.Unlock()
	if session == nil {
		return nil, fmt.Errorf("not connected")
	}
	var tools []ToolInfo
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		info := ToolInfo{
			Name:        t.Name,
			Title:       t.Title,
			Description: t.Description,
		}
		if info.Title == "" && t.Annotations != nil {
			info.Title = t.Annotations.Title
		}
		if schema, ok := t.InputSchema.(map[string]any); ok {
			info.InputSchema = schema
		} else if t.InputSchema != nil {
			// Round-trip unusual schema values so the page still gets JSON.
			if b, err := json.Marshal(t.InputSchema); err == nil {
				_ = json.Unmarshal(b, &info.InputSchema)
			}
		}
		tools = append(tools, info)
	}
	return tools, nil
}

// CallTool calls the named tool. argsJSON holds a JSON object of arguments,
// or "" for none. It is passed through as raw JSON so large integers keep
// their exact digits.
func (m *Mcp) CallTool(ctx context.Context, name, argsJSON string) (*CallResult, error) {
	m.mu.Lock()
	session := m.session
	m.mu.Unlock()
	if session == nil {
		return nil, fmt.Errorf("not connected")
	}
	var args json.RawMessage
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return nil, fmt.Errorf("arguments are not valid JSON: %w", err)
		}
	}
	start := time.Now()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	duration := time.Since(start)
	if err != nil {
		return nil, err
	}
	raw, _ := json.MarshalIndent(result, "", "  ")
	cr := &CallResult{
		ToolName:   name,
		IsError:    result.IsError,
		Content:    contentBlocks(result.Content),
		DurationMS: duration.Milliseconds(),
		Raw:        string(raw),
	}
	if result.StructuredContent != nil {
		cr.Structured = result.StructuredContent
	}
	return cr, nil
}

// ListResources returns the server's resources, following list pagination.
func (m *Mcp) ListResources(ctx context.Context) ([]ResourceInfo, error) {
	m.mu.Lock()
	session := m.session
	m.mu.Unlock()
	if session == nil {
		return nil, fmt.Errorf("not connected")
	}
	var resources []ResourceInfo
	for r, err := range session.Resources(ctx, nil) {
		if err != nil {
			return nil, err
		}
		resources = append(resources, ResourceInfo{
			URI:         r.URI,
			Name:        r.Name,
			Description: r.Description,
			MimeType:    r.MIMEType,
		})
	}
	return resources, nil
}

// ReadResource reads one resource by URI.
func (m *Mcp) ReadResource(ctx context.Context, uri string) (*ReadResourceResult, error) {
	m.mu.Lock()
	session := m.session
	m.mu.Unlock()
	if session == nil {
		return nil, fmt.Errorf("not connected")
	}
	result, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return nil, err
	}
	contents := make([]ResourceContent, 0, len(result.Contents))
	for _, c := range result.Contents {
		rc := ResourceContent{URI: c.URI, MimeType: c.MIMEType, Text: c.Text}
		if len(c.Blob) > 0 {
			// The SDK decodes the wire base64 into raw bytes; re-encode it.
			rc.Blob = base64.StdEncoding.EncodeToString(c.Blob)
		}
		contents = append(contents, rc)
	}
	return &ReadResourceResult{Contents: contents}, nil
}

// ListPrompts returns the server's prompts, following list pagination.
func (m *Mcp) ListPrompts(ctx context.Context) ([]PromptInfo, error) {
	m.mu.Lock()
	session := m.session
	m.mu.Unlock()
	if session == nil {
		return nil, fmt.Errorf("not connected")
	}
	var prompts []PromptInfo
	for p, err := range session.Prompts(ctx, nil) {
		if err != nil {
			return nil, err
		}
		pi := PromptInfo{Name: p.Name, Title: p.Title, Description: p.Description}
		for _, a := range p.Arguments {
			pi.Arguments = append(pi.Arguments, PromptArgInfo{
				Name:        a.Name,
				Description: a.Description,
				Required:    a.Required,
			})
		}
		prompts = append(prompts, pi)
	}
	return prompts, nil
}

// GetPrompt renders the named prompt. argsJSON holds a JSON object of
// argument values, or "" for none.
func (m *Mcp) GetPrompt(ctx context.Context, name, argsJSON string) ([]PromptMessage, error) {
	m.mu.Lock()
	session := m.session
	m.mu.Unlock()
	if session == nil {
		return nil, fmt.Errorf("not connected")
	}
	var args map[string]string
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return nil, fmt.Errorf("arguments are not valid JSON: %w", err)
		}
	}
	result, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err
	}
	messages := make([]PromptMessage, 0, len(result.Messages))
	for _, msg := range result.Messages {
		messages = append(messages, PromptMessage{
			Role:    string(msg.Role),
			Content: contentBlock(msg.Content),
		})
	}
	return messages, nil
}

// formatLogData renders a logging/message payload: strings as they are,
// anything else as JSON.
func formatLogData(level, data any) string {
	if s, ok := data.(string); ok {
		return fmt.Sprintf("[%s] %s", level, s)
	}
	if b, err := json.Marshal(data); err == nil {
		return fmt.Sprintf("[%s] %s", level, b)
	}
	return fmt.Sprintf("[%s] %v", level, data)
}

// contentBlocks converts SDK content values to the page's blocks.
func contentBlocks(contents []mcp.Content) []ContentBlock {
	blocks := make([]ContentBlock, 0, len(contents))
	for _, c := range contents {
		blocks = append(blocks, contentBlock(c))
	}
	return blocks
}

func contentBlock(c mcp.Content) ContentBlock {
	switch v := c.(type) {
	case *mcp.TextContent:
		return ContentBlock{Type: "text", Text: v.Text}
	case *mcp.ImageContent:
		return ContentBlock{Type: "image", MimeType: v.MIMEType, Data: base64.StdEncoding.EncodeToString(v.Data)}
	case *mcp.AudioContent:
		return ContentBlock{Type: "audio", MimeType: v.MIMEType, Data: base64.StdEncoding.EncodeToString(v.Data)}
	case *mcp.ResourceLink:
		return ContentBlock{Type: "resource_link", URI: v.URI, Text: v.Name}
	case *mcp.EmbeddedResource:
		b := ContentBlock{Type: "resource"}
		if r := v.Resource; r != nil {
			b.URI, b.MimeType, b.Text = r.URI, r.MIMEType, r.Text
			if len(r.Blob) > 0 {
				b.Data = base64.StdEncoding.EncodeToString(r.Blob)
			}
		}
		return b
	default:
		// Unknown content type: show its JSON.
		if b, err := json.Marshal(c); err == nil {
			return ContentBlock{Type: "unknown", Text: string(b)}
		}
		return ContentBlock{Type: "unknown"}
	}
}

// emit sends an event to the app's window, if it is still open.
func (m *Mcp) emit(e *mygo.Event[struct{}]) {
	if w := m.windowOf(); w != nil {
		_ = e.Emit(w, struct{}{})
	}
}

func (m *Mcp) emitVal[T any](e *mygo.Event[T], v T) {
	if w := m.windowOf(); w != nil {
		_ = e.Emit(w, v)
	}
}

func (m *Mcp) windowOf() *mygo.Window {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.window
}
