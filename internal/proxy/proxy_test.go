package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/faranjit/pgshard/internal/audit"
	"github.com/faranjit/pgshard/internal/config"
	"github.com/faranjit/pgshard/internal/policy"
	"github.com/faranjit/pgshard/internal/protocol"
	"github.com/faranjit/pgshard/internal/router"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/log/noop"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// startSession runs a proxy session against shardAddr and returns the client end.
func startSession(t *testing.T, shardAddr string) net.Conn {
	return startSessionTimeout(t, shardAddr, 5*time.Second)
}

func startSessionTimeout(t *testing.T, shardAddr string, timeout time.Duration) net.Conn {
	t.Helper()

	cfg := &config.Config{
		ShardKey:     "id",
		QueryTimeout: timeout,
		Shards:       []config.ShardConfig{{Name: "shard0", Addr: shardAddr}},
	}
	p := New(cfg, router.New("id", 1), policy.New(nil), audit.New(noop.NewLoggerProvider()))

	client, server := net.Pipe()
	t.Cleanup(func() { client.Close() })
	go p.handleClient(server)

	client.SetDeadline(time.Now().Add(5 * time.Second))

	// StartupMessage: length, version 3.0, user=test, terminator.
	var body bytes.Buffer
	binary.Write(&body, binary.BigEndian, int32(protocol.ProtocolV30))
	body.WriteString("user\x00test\x00\x00")
	startup := make([]byte, 4, 4+body.Len())
	binary.BigEndian.PutUint32(startup, uint32(4+body.Len()))
	if _, err := client.Write(append(startup, body.Bytes()...)); err != nil {
		t.Fatal(err)
	}

	expectTypes(t, client, protocol.MsgAuthentication, protocol.MsgReadyForQuery)
	return client
}

func sendQuery(t *testing.T, c net.Conn, sql string) {
	t.Helper()
	msg := &protocol.Message{Type: protocol.MsgQuery, Payload: []byte(sql + "\x00")}
	if err := protocol.WriteMessage(c, msg); err != nil {
		t.Fatal(err)
	}
}

func expectTypes(t *testing.T, c net.Conn, want ...byte) []*protocol.Message {
	t.Helper()
	var got []*protocol.Message
	for _, w := range want {
		msg, err := protocol.ReadMessage(c)
		if err != nil {
			t.Fatalf("waiting for %q: %v", w, err)
		}
		if msg.Type != w {
			t.Fatalf("got %q, want %q", msg.Type, w)
		}
		got = append(got, msg)
	}
	return got
}

// A dead shard must produce an error, and the session must stay usable.
func TestDeadShardKeepsSessionOpen(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens here now

	c := startSession(t, addr)

	for range 2 {
		sendQuery(t, c, "SELECT * FROM users WHERE id = 1")
		msgs := expectTypes(t, c, protocol.MsgErrorResponse, protocol.MsgReadyForQuery)
		if !bytes.Contains(msgs[0].Payload, []byte(protocol.SQLStateConnectionFailure)) {
			t.Errorf("error does not carry %s: %q", protocol.SQLStateConnectionFailure, msgs[0].Payload)
		}
	}
}

// A backend asking for a password must not hang the session.
func TestBackendAuthRequestIsReported(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if _, err := protocol.ReadStartup(conn); err != nil {
			return
		}
		// AuthenticationSASL: code 10. Then wait, like a real server would.
		protocol.WriteMessage(conn, &protocol.Message{Type: protocol.MsgAuthentication, Payload: []byte{0, 0, 0, 10}})
		time.Sleep(10 * time.Second)
	}()

	c := startSession(t, ln.Addr().String())
	sendQuery(t, c, "SELECT * FROM users WHERE id = 1")
	expectTypes(t, c, protocol.MsgErrorResponse, protocol.MsgReadyForQuery)
}

// A shard that accepts then goes quiet fails with 57014, and the session
// stays usable. The hang is during startup drain, before the query is sent.
func TestSlowShardTimesOut(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if _, err := protocol.ReadStartup(conn); err != nil {
					return
				}
				io.Copy(io.Discard, conn)
			}()
		}
	}()

	c := startSessionTimeout(t, ln.Addr().String(), 200*time.Millisecond)

	for range 2 {
		start := time.Now()
		sendQuery(t, c, "SELECT * FROM users WHERE id = 1")
		msgs := expectTypes(t, c, protocol.MsgErrorResponse, protocol.MsgReadyForQuery)
		if elapsed := time.Since(start); elapsed >= time.Second {
			t.Fatalf("took %s, want well under 1s", elapsed)
		}
		if !bytes.Contains(msgs[0].Payload, []byte(protocol.SQLStateQueryCanceled)) {
			t.Fatalf("error does not carry %s: %q", protocol.SQLStateQueryCanceled, msgs[0].Payload)
		}
	}
}

func TestQuerySpanStatus(t *testing.T) {
	tests := []struct {
		name     string
		decision string
		sqlstate string
		reason   string
		queryErr error
		status   codes.Code
	}{
		{name: "clean allow", decision: audit.DecisionAllow, status: codes.Ok},
		{name: "deny", decision: audit.DecisionDeny, sqlstate: protocol.SQLStateInsufficientPriv, status: codes.Error},
		{name: "reject", decision: audit.DecisionReject, sqlstate: protocol.SQLStateFeatureNotSupported, status: codes.Error},
		{name: "shard unavailable", decision: audit.DecisionAllow, sqlstate: protocol.SQLStateConnectionFailure, status: codes.Error},
		{name: "backend startup rejected", decision: audit.DecisionAllow, reason: "backend rejected startup", status: codes.Error},
		{name: "query interrupted", decision: audit.DecisionAllow, queryErr: errors.New("EOF reading backend"), status: codes.Error},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			provider := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
			_, span := provider.Tracer("pgshard").Start(context.Background(), "query")
			s := session{proxy: &Proxy{audit: audit.New(noop.NewLoggerProvider())}}
			s.recordQuery(span, time.Now().Add(-125*time.Microsecond), audit.Record{
				Agent: "test", Decision: tt.decision, Route: audit.RouteKeyed, SQLState: tt.sqlstate, Reason: tt.reason,
			}, tt.queryErr)
			span.End()
			recorded := recorder.Ended()[0]
			if got := recorded.Status().Code; got != tt.status {
				t.Fatalf("span status = %v, want %v", got, tt.status)
			}
			for _, attr := range recorded.Attributes() {
				if attr.Key == "duration_us" && attr.Value.AsInt64() >= 125 {
					return
				}
			}
			t.Fatal("query span has no microsecond duration")
		})
	}
}
