package audit

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestWriteDeny(t *testing.T) {
	var buf bytes.Buffer
	l := New()
	l.log = slog.New(slog.NewJSONHandler(&buf, nil))
	done := make(chan struct{})

	go func() {
		l.Run()
		close(done)
	}()

	l.Write(Record{
		Conn:     7,
		Agent:    "-",
		Op:       "DELETE",
		Tables:   []string{"users"},
		Route:    RouteNone,
		Decision: DecisionDeny,
		Reason:   "operation not allowed for this agent: DELETE",
		SQLState: "42501",
		Duration: 125 * time.Microsecond,
		Rows:     0,
	})

	l.Close()
	<-done

	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got["decision"] != DecisionDeny || got["sqlstate"] != "42501" || got["route"] != RouteNone {
		t.Fatalf("line = %s", buf.Bytes())
	}
	if shards, ok := got["shards"].([]any); !ok || len(shards) != 0 {
		t.Fatalf("shards = %#v, want []", got["shards"])
	}
	if got["duration_us"] != float64(125) {
		t.Fatalf("duration_us = %v, want 125", got["duration_us"])
	}
	if _, ok := got["duration_ms"]; ok {
		t.Fatal("audit record still contains duration_ms")
	}
}

func TestWriteBlocksWhenFull(t *testing.T) {
	l := New()
	l.log = slog.New(slog.NewJSONHandler(io.Discard, nil))
	for range cap(l.ch) {
		l.Write(Record{})
	}

	done := make(chan struct{})
	go func() {
		l.Write(Record{Conn: 999})
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("write did not block")
	case <-time.After(50 * time.Millisecond):
	}

	go l.Run()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("write still blocked after the reader started")
	}
	l.Close()
}
