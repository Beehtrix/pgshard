package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/faranjit/pgshard/internal/audit"
	"github.com/faranjit/pgshard/internal/config"
	"github.com/faranjit/pgshard/internal/policy"
	"github.com/faranjit/pgshard/internal/protocol"
	"github.com/faranjit/pgshard/internal/router"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/log/noop"
	sdklog "go.opentelemetry.io/otel/sdk/log"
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
	return startSessionWith(t, p)
}

// startSessionWith runs a session on p and returns the client end, after startup.
func startSessionWith(t *testing.T, p *Proxy) net.Conn {
	t.Helper()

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
		})
	}
}

// A keyed backend error must carry the backend's SQLSTATE,
// so the audit record is not a clean allow and the span is Error.
func TestKeyedBackendErrorSQLState(t *testing.T) {
	tests := []struct {
		name      string
		reply     *protocol.Message
		atStartup bool
		want      string
	}{
		{"query error", protocol.ErrorResponse("42P01", "relation \"nope\" does not exist"), false, "42P01"},
		{"startup rejected", protocol.ErrorResponse("3D000", "database \"nope\" does not exist"), true, "3D000"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			previous := otel.GetTracerProvider()
			rec := tracetest.NewSpanRecorder()
			otel.SetTracerProvider(trace.NewTracerProvider(trace.WithSpanProcessor(rec)))
			t.Cleanup(func() { otel.SetTracerProvider(previous) })

			c := startSession(t, errorShard(t, tt.reply, tt.atStartup))
			sendQuery(t, c, "SELECT * FROM nope WHERE id = 1")
			expectTypes(t, c, protocol.MsgErrorResponse, protocol.MsgReadyForQuery)

			span := rootSpan(t, rec)
			if span.Status().Code != codes.Error {
				t.Errorf("status = %v, want Error", span.Status().Code)
			}

			var got string
			for _, attr := range span.Attributes() {
				if attr.Key == "sqlstate" {
					got = attr.Value.AsString()
				}
			}

			if got != tt.want {
				t.Errorf("sqlstate = %q, want %q", got, tt.want)
			}
		})
	}
}

// errorShard accepts one connection and answers with reply.
// With atStartup, reply replaces the handshake, like a backend refusing the database.
// Otherwise the handshake succeeds and reply answers the query.
func errorShard(t *testing.T, reply *protocol.Message, atStartup bool) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()

		if _, err := protocol.ReadStartup(conn); err != nil {
			return
		}

		if atStartup {
			protocol.WriteMessage(conn, reply)
			return
		}

		protocol.WriteMessage(conn, protocol.AuthenticationOk())
		protocol.WriteMessage(conn, protocol.ReadyForQuery(protocol.TxIdle))

		if _, err := protocol.ReadMessage(conn); err != nil {
			return
		}

		protocol.WriteMessage(conn, reply)
		protocol.WriteMessage(conn, protocol.ReadyForQuery(protocol.TxIdle))
	}()
	return ln.Addr().String()
}

// rootSpan waits for the query's root span. handleQuery ends it after the
// client already has ReadyForQuery, so it can lag the reply a little.
// The shard's child span is also named "query", hence the parent check.
func rootSpan(t *testing.T, rec *tracetest.SpanRecorder) trace.ReadOnlySpan {
	t.Helper()
	deadline := time.Now().Add(time.Second)

	for time.Now().Before(deadline) {
		for _, s := range rec.Ended() {
			if s.Name() == "query" && !s.Parent().IsValid() {
				return s
			}
		}
		time.Sleep(10 * time.Millisecond)
	}

	t.Fatal("no root query span recorded")

	return nil
}

// memExporter keeps exported audit records. It is a copy of the one in the
// audit tests, which this package cannot import.
type memExporter struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (e *memExporter) Export(_ context.Context, rs []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range rs {
		e.records = append(e.records, r.Clone())
	}
	return nil
}

func (e *memExporter) Shutdown(context.Context) error   { return nil }
func (e *memExporter) ForceFlush(context.Context) error { return nil }

func (e *memExporter) record(i int) (sdklog.Record, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.records) <= i {
		return sdklog.Record{}, false
	}
	return e.records[i], true
}

// A deny used to log duration_ms 0, because it takes well under a millisecond.
func TestDenyDurationUs(t *testing.T) {
	exp := &memExporter{}
	logs := audit.New(sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exp))))
	go logs.Run()

	cfg := &config.Config{
		ShardKey:     "id",
		QueryTimeout: 5 * time.Second,
		Shards:       []config.ShardConfig{{Name: "shard0", Addr: "127.0.0.1:1"}},
	}
	// The test session has no agent ID, so it is unknown to this policy and
	// every query is denied before a shard is dialled.
	pol := policy.New([]config.AgentConfig{{ID: "reporting-bot", Operations: []string{"*"}, Tables: []string{"*"}}})
	c := startSessionWith(t, New(cfg, router.New("id", 1), pol, logs))

	// The first query in the binary pays a one-time setup cost of a few ms
	// (measured 4.8ms), which would hide a millisecond regression. Check the
	// second deny, which takes a few hundred µs.
	for range 2 {
		sendQuery(t, c, "SELECT * FROM users WHERE id = 1")
		expectTypes(t, c, protocol.MsgErrorResponse, protocol.MsgReadyForQuery)
	}

	// handleQuery sends the error before it writes the audit record.
	deadline := time.Now().Add(time.Second)
	rec, ok := exp.record(1)
	for !ok && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		rec, ok = exp.record(1)
	}
	if !ok {
		t.Fatal("no second audit record exported")
	}

	got := map[string]attribute.Value{}
	rec.WalkAttributes(func(kv attribute.KeyValue) bool {
		got[string(kv.Key)] = kv.Value
		return true
	})
	if got["decision"].AsString() != audit.DecisionDeny {
		t.Fatalf("decision = %q, want deny", got["decision"].AsString())
	}
	if us := got["duration_us"].AsInt64(); us <= 0 {
		t.Errorf("duration_us = %d, want > 0", us)
	}
}
