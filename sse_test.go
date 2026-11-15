package signalcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestListenerReceivesDataMessage(t *testing.T) {
	sseData := `{"account":"+1234567890","envelope":{"source":"+9876543210","sourceUuid":"sender-uuid","sourceName":"Test User","sourceDevice":1,"timestamp":1700000000000,"dataMessage":{"timestamp":1700000000000,"message":"Hello from SSE"}}}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/events" {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)

		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("expected http.Flusher")
			return
		}

		fmt.Fprintf(w, "data:%s\n\n", sseData)
		flusher.Flush()

		time.Sleep(200 * time.Millisecond)
	}))
	defer server.Close()

	client := NewClient(server.URL, "+1234567890")
	listener := NewListener(client)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var received []Envelope
	var mu sync.Mutex

	go func() {
		_ = listener.Listen(ctx, func(env Envelope) error {
			mu.Lock()
			received = append(received, env)
			mu.Unlock()
			cancel()
			return nil
		})
	}()

	<-ctx.Done()

	mu.Lock()
	defer mu.Unlock()

	if len(received) == 0 {
		t.Fatal("expected at least one envelope")
	}

	env := received[0]
	if env.SourceUUID != "sender-uuid" {
		t.Errorf("expected sourceUuid 'sender-uuid', got %q", env.SourceUUID)
	}
	if env.DataMessage == nil {
		t.Fatal("expected DataMessage to be set")
	}
	if env.DataMessage.Message != "Hello from SSE" {
		t.Errorf("expected message 'Hello from SSE', got %q", env.DataMessage.Message)
	}
}

func TestListenerEscapesAccountQuery(t *testing.T) {
	const account = "+1234567890"
	sseData := `{"account":"+1234567890","envelope":{"source":"+9876543210","sourceUuid":"sender-uuid","timestamp":1700000000000}}`

	gotAccount := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case gotAccount <- r.URL.Query().Get("account"):
		default:
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}

		fmt.Fprintf(w, "data:%s\n\n", sseData)
		flusher.Flush()

		time.Sleep(200 * time.Millisecond)
	}))
	defer server.Close()

	client := NewClient(server.URL, account)
	listener := NewListener(client)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	received := make(chan struct{}, 1)
	go func() {
		_ = listener.Listen(ctx, func(env Envelope) error {
			select {
			case received <- struct{}{}:
			default:
			}
			cancel()
			return nil
		})
	}()

	select {
	case got := <-gotAccount:
		if got != account {
			t.Errorf("expected account query %q, got %q", account, got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("listener never connected to the server")
	}

	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("handler never received the envelope")
	}
}

func TestListenerReceivesDirectEnvelope(t *testing.T) {
	sseData := `{"source":"+9876543210","sourceUuid":"direct-uuid","timestamp":1700000000000,"dataMessage":{"timestamp":1700000000000,"message":"Direct envelope"}}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}

		fmt.Fprintf(w, "event:message\ndata:%s\n\n", sseData)
		flusher.Flush()
		time.Sleep(200 * time.Millisecond)
	}))
	defer server.Close()

	client := NewClient(server.URL, "+1234567890")
	listener := NewListener(client)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var received []Envelope
	var mu sync.Mutex

	go func() {
		_ = listener.Listen(ctx, func(env Envelope) error {
			mu.Lock()
			received = append(received, env)
			mu.Unlock()
			cancel()
			return nil
		})
	}()

	<-ctx.Done()

	mu.Lock()
	defer mu.Unlock()

	if len(received) == 0 {
		t.Fatal("expected at least one envelope")
	}

	if received[0].SourceUUID != "direct-uuid" {
		t.Errorf("expected sourceUuid 'direct-uuid', got %q", received[0].SourceUUID)
	}
}

func TestListenerSSEComments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}

		fmt.Fprint(w, ": this is a comment\n")
		fmt.Fprint(w, "data:{\"source\":\"+1\",\"sourceUuid\":\"u1\",\"timestamp\":1}\n\n")
		flusher.Flush()
		time.Sleep(200 * time.Millisecond)
	}))
	defer server.Close()

	client := NewClient(server.URL, "+1234567890")
	listener := NewListener(client)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var count int
	var mu sync.Mutex

	go func() {
		_ = listener.Listen(ctx, func(env Envelope) error {
			mu.Lock()
			count++
			mu.Unlock()
			cancel()
			return nil
		})
	}()

	<-ctx.Done()

	mu.Lock()
	defer mu.Unlock()

	if count != 1 {
		t.Errorf("expected 1 event (comment should be skipped), got %d", count)
	}
}

func TestListenerReconnectsOnError(t *testing.T) {
	var attempts int
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		attempt := attempts
		mu.Unlock()

		if attempt == 1 {
			http.Error(w, "server error", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, ok := w.(http.Flusher)
		if !ok {
			return
		}
		fmt.Fprint(w, "data:{\"source\":\"+1\",\"sourceUuid\":\"reconnect-uuid\",\"timestamp\":1}\n\n")
		flusher.Flush()
		time.Sleep(200 * time.Millisecond)
	}))
	defer server.Close()

	client := NewClient(server.URL, "+1234567890")
	listener := NewListener(client)
	listener.httpClient = &http.Client{Timeout: 0}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var received []Envelope
	var recvMu sync.Mutex

	go func() {
		_ = listener.Listen(ctx, func(env Envelope) error {
			recvMu.Lock()
			received = append(received, env)
			recvMu.Unlock()
			cancel()
			return nil
		})
	}()

	<-ctx.Done()

	recvMu.Lock()
	defer recvMu.Unlock()

	if len(received) == 0 {
		t.Fatal("expected envelope after reconnect")
	}
	if received[0].SourceUUID != "reconnect-uuid" {
		t.Errorf("expected 'reconnect-uuid', got %q", received[0].SourceUUID)
	}
}

func TestListenerCancelsDuringReconnectBackoff(t *testing.T) {
	connected := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case connected <- struct{}{}:
		default:
		}
		http.Error(w, "server error", http.StatusInternalServerError)
	}))
	defer server.Close()

	client := NewClient(server.URL, "+1234567890")
	listener := NewListener(client)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- listener.Listen(ctx, func(env Envelope) error {
			return fmt.Errorf("handler should not be called for failed connections")
		})
	}()

	select {
	case <-connected:
	case <-time.After(2 * time.Second):
		t.Fatal("listener never connected to the server")
	}

	cancel()

	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("listener did not stop promptly after cancellation")
	}
}

func TestListenerConnectErrorUsesBoundedPreview(t *testing.T) {
	body := strings.Repeat("x", 600)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, body, http.StatusServiceUnavailable)
	}))
	defer server.Close()

	client := NewClient(server.URL, "+1234567890")
	listener := NewListener(client)

	err := listener.connect(context.Background(), server.URL+"/api/v1/events", func(env Envelope) error {
		return nil
	})
	if err == nil {
		t.Fatal("expected connect error")
	}

	errText := err.Error()
	if !strings.Contains(errText, "SSE connect failed: 503") {
		t.Fatalf("expected status in error, got %q", errText)
	}
	if !strings.HasSuffix(errText, "...") {
		t.Fatalf("expected truncated preview suffix, got %q", errText)
	}
	if len(errText) > 550 {
		t.Fatalf("expected bounded error length, got %d", len(errText))
	}
}

// Track reads and closure without relying on HTTP transport buffering.
type trackedErrorBody struct {
	io.Reader
	bytesRead int
	closed    bool
}

func (body *trackedErrorBody) Read(buffer []byte) (int, error) {
	count, err := body.Reader.Read(buffer)
	body.bytesRead += count
	return count, err
}

func (body *trackedErrorBody) Close() error {
	body.closed = true
	return nil
}

type errorResponseTransport struct {
	body io.ReadCloser
}

func (transport errorResponseTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: transport.body, Header: make(http.Header)}, nil
}

func TestListenerBoundsErrorResponseBody(t *testing.T) {
	body := &trackedErrorBody{Reader: strings.NewReader(strings.Repeat("unavailable ", 100000))}
	listener := NewListener(NewClient("http://localhost", "account"))
	listener.httpClient = &http.Client{Transport: errorResponseTransport{body: body}}
	err := listener.connect(t.Context(), "http://localhost/api/v1/events", func(Envelope) error {
		t.Fatal("error responses must not dispatch envelopes")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "SSE connect failed: 503 unavailable") {
		t.Fatalf("expected status and body diagnostic, got %v", err)
	}
	if body.bytesRead > 4096 {
		t.Errorf("read %d bytes of error body; want at most 4096", body.bytesRead)
	}
	if !body.closed {
		t.Error("error response body was not closed")
	}
}

// A server that closes a successful stream must not trigger a reconnect storm.
func TestListenerDelaysReconnectAfterEOF(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	listener := NewListener(NewClient(server.URL, "account"))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	err := listener.Listen(ctx, func(Envelope) error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Listen returned %v; want context deadline", err)
	}
	if count := requests.Load(); count != 1 {
		t.Fatalf("opened %d streams before retry delay elapsed; want 1", count)
	}
}
