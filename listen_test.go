package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// listenTestServer serves one endpoint: a POST whose body carries the
// subscriptions/listen JSON-RPC call gets an event-stream response that ends
// right away (server closed the stream); anything else gets an empty 200.
func listenTestServer(t *testing.T, hang chan struct{}) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if !strings.Contains(string(body), listenMarker) {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write([]byte("event: message\ndata: {}\n\n"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if hang != nil {
			<-hang // keep the stream open until the test lets it go
		}
	}))
}

// TestListenStreamEndReported: when the server ends the subscriptions/listen
// stream, the wrapped body reports it ("stream ended by server" for a clean
// EOF).
func TestListenStreamEndReported(t *testing.T) {
	srv := listenTestServer(t, nil)
	defer srv.Close()

	got := make(chan string, 1)
	client := headerClient(nil, func(reason string) { got <- reason })

	resp, err := client.Post(srv.URL, "application/json", strings.NewReader(`{"method":"subscriptions/listen"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body) // read to EOF, like the SDK does

	select {
	case reason := <-got:
		if reason != "stream ended by server" {
			t.Errorf("reported reason = %q, want %q", reason, "stream ended by server")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream end was not reported")
	}
}

// TestListenStreamClientCloseSilent: when the client itself closes the stream
// (session teardown), nothing is reported — that is not a server problem.
func TestListenStreamClientCloseSilent(t *testing.T) {
	hang := make(chan struct{})
	srv := listenTestServer(t, hang)
	defer srv.Close()
	defer close(hang)

	got := make(chan string, 1)
	client := headerClient(nil, func(reason string) { got <- reason })

	resp, err := client.Post(srv.URL, "application/json", strings.NewReader(`{"method":"subscriptions/listen"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	select {
	case reason := <-got:
		t.Errorf("client-initiated close was reported: %q", reason)
	case <-time.After(300 * time.Millisecond):
		// silent, as it should be
	}
}

// TestListenStreamNotWrappedForOtherCalls: only subscriptions/listen responses
// are wrapped; a plain request whose body ends on its own reports nothing.
func TestListenStreamNotWrappedForOtherCalls(t *testing.T) {
	srv := listenTestServer(t, nil)
	defer srv.Close()

	got := make(chan string, 1)
	client := headerClient(nil, func(reason string) { got <- reason })

	resp, err := client.Post(srv.URL, "application/json", strings.NewReader(`{"method":"tools/list"}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	select {
	case reason := <-got:
		t.Errorf("non-listen request was reported: %q", reason)
	case <-time.After(300 * time.Millisecond):
		// silent, as it should be
	}
}
