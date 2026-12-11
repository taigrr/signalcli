package signalcli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type callRoundTripper func(*http.Request) (*http.Response, error)

func (transport callRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

type callResponseBody struct {
	io.Reader
	closed bool
}

func (body *callResponseBody) Close() error {
	body.closed = true
	return nil
}

type callFailingReader struct{ err error }

func (reader callFailingReader) Read([]byte) (int, error) { return 0, reader.err }

func TestCallTransportError(t *testing.T) {
	transportErr := errors.New("transport unavailable")
	type contextKey struct{}
	ctx := context.WithValue(context.Background(), contextKey{}, "request context")
	client := NewClient("http://signal.invalid", "account").WithHTTPClient(&http.Client{
		Transport: callRoundTripper(func(request *http.Request) (*http.Response, error) {
			if request.Context().Value(contextKey{}) != "request context" {
				t.Error("caller context was not forwarded")
			}
			return nil, transportErr
		}),
	})
	result, err := client.Call(ctx, "test", nil)
	if result != nil || !errors.Is(err, transportErr) {
		t.Fatalf("Call = (%s, %v), want nil result and original transport error", result, err)
	}
	if !strings.Contains(err.Error(), "do request:") {
		t.Fatalf("missing transport error context: %v", err)
	}
}

func TestCallResponseBodyLifecycle(t *testing.T) {
	readErr := errors.New("response interrupted")
	tests := []struct {
		name       string
		status     int
		reader     io.Reader
		wantError  string
		wantResult string
		wantCause  error
	}{
		{name: "success", status: http.StatusOK, reader: strings.NewReader(`{"result":{"ok":true}}`), wantResult: `{"ok":true}`},
		{name: "invalid JSON", status: http.StatusOK, reader: strings.NewReader(`{`), wantError: "unmarshal response:"},
		{name: "HTTP failure", status: http.StatusServiceUnavailable, reader: strings.NewReader(`{"result":{}}`), wantError: "unexpected http status"},
		{name: "RPC failure", status: http.StatusInternalServerError, reader: strings.NewReader(`{"error":{"code":-1,"message":"rejected","data":{"retry":false}}}`), wantError: "signal-cli error -1: rejected"},
		{name: "read failure", status: http.StatusOK, reader: callFailingReader{err: readErr}, wantError: "read response:", wantCause: readErr},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := &callResponseBody{Reader: test.reader}
			client := NewClient("http://signal.invalid", "account").WithHTTPClient(&http.Client{
				Transport: callRoundTripper(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: test.status, Status: http.StatusText(test.status), Header: make(http.Header), Body: body}, nil
				}),
			})
			result, err := client.Call(context.Background(), "test", nil)
			if !body.closed {
				t.Error("response body was not closed")
			}
			if test.wantError == "" {
				if err != nil || string(result) != test.wantResult {
					t.Fatalf("Call = (%s, %v), want %s", result, err, test.wantResult)
				}
				return
			}
			if result != nil || err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("Call = (%s, %v), want nil result and error containing %q", result, err, test.wantError)
			}
			if test.wantCause != nil && !errors.Is(err, test.wantCause) {
				t.Errorf("lost error identity: %v", err)
			}
			if test.name == "RPC failure" {
				var rpcErr *RPCError
				if !errors.As(err, &rpcErr) || rpcErr.Code != -1 || string(rpcErr.Data) != `{"retry":false}` {
					t.Errorf("RPC error details lost: %v", err)
				}
			}
		})
	}
}
