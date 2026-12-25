package signalcli

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestReadEventsStreamBoundaries(t *testing.T) {
	const first = `{"timestamp":1,"sourceUuid":"first"}`
	const second = `{"timestamp":2,"sourceUuid":"second"}`
	tests := []struct {
		name   string
		stream string
		want   []string
	}{
		{"multiple events", "data:" + first + "\n\ndata:" + second + "\n\n", []string{"first", "second"}},
		{"CRLF", "data: " + first + "\r\n\r\n", []string{"first"}},
		{"multiline JSON", "data: {\n: keepalive\ndata: \"timestamp\":1,\ndata: \"sourceUuid\":\"first\"}\n\n", []string{"first"}},
		{"malformed event recovery", "data:{invalid}\n\ndata:" + second + "\n\n", []string{"second"}},
		{"comments and unknown fields", ":keepalive\nretry: 5000\nunknown: value\nevent:message\nid:1\ndata:" + first + "\n\n", []string{"first"}},
		{"empty events", "\n\ndata:\n\ndata:" + first + "\n\n", []string{"first"}},
		{"unterminated event discarded", "data:" + first + "\n\ndata:" + second + "\n", []string{"first"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			listener := NewListener(NewClient("http://localhost", "account"))
			var got []string
			err := listener.readEvents(t.Context(), strings.NewReader(test.stream), func(envelope Envelope) error {
				got = append(got, envelope.SourceUUID)
				// Application errors must not prevent delivery of subsequent events.
				return errors.New("application handler failed")
			})
			if err != nil {
				t.Fatalf("readEvents: %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("received %v, want %v", got, test.want)
			}
		})
	}
}

type failingEventReader struct{ err error }

func (reader failingEventReader) Read([]byte) (int, error) { return 0, reader.err }

func TestReadEventsReadFailure(t *testing.T) {
	sentinel := errors.New("stream interrupted")
	stream := io.MultiReader(strings.NewReader("data:{\"timestamp\":1}\n\n"), failingEventReader{err: sentinel})
	listener := NewListener(NewClient("http://localhost", "account"))
	count := 0
	err := listener.readEvents(t.Context(), stream, func(Envelope) error { count++; return nil })
	if !errors.Is(err, sentinel) {
		t.Fatalf("got %v, want stream error", err)
	}
	if count != 1 {
		t.Fatalf("delivered %d events before read failure, want 1", count)
	}
}

func TestReadEventsRejectsOversizedLine(t *testing.T) {
	listener := NewListener(NewClient("http://localhost", "account"))
	err := listener.readEvents(t.Context(), strings.NewReader("data:"+strings.Repeat("x", 1024*1024)+"\n\n"), func(Envelope) error {
		t.Fatal("oversized event must not be dispatched")
		return nil
	})
	if err == nil {
		t.Fatal("expected scanner error for oversized line")
	}
}

func TestReadEventsCancellationStopsBufferedDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener := NewListener(NewClient("http://localhost", "account"))
	count := 0
	err := listener.readEvents(ctx, strings.NewReader(strings.Repeat("data:{\"timestamp\":1}\n\n", 2)), func(Envelope) error {
		count++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if count != 1 {
		t.Fatalf("received %d events, want 1", count)
	}
}
