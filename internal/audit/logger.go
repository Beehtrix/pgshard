package audit

import (
	"log/slog"
	"os"
)

const capacity = 256

type Logger struct {
	ch  chan Record
	log *slog.Logger
}

func New() *Logger {
	return &Logger{
		ch:  make(chan Record, capacity),
		log: slog.New(slog.NewJSONHandler(os.Stdout, nil)),
	}
}

// Write blocks when the channel is full. That is the audit choice:
// a slow writer stalls queries, and a record is not dropped.
func (l *Logger) Write(r Record) {
	l.ch <- r
}

func (l *Logger) Run() {
	for r := range l.ch {
		l.emit(r)
	}
}

// Close unblocks Run after the records already queued have been written.
func (l *Logger) Close() {
	close(l.ch)
}

func (l *Logger) emit(r Record) {
	l.log.Info("audit",
		"conn", r.Conn,
		"agent", r.Agent,
		"op", r.Op,
		"tables", orEmpty(r.Tables),
		"shards", orEmpty(r.Shards),
		"route", r.Route,
		"decision", r.Decision,
		"reason", r.Reason,
		"sqlstate", r.SQLState,
		"duration_us", r.Duration.Microseconds(),
		"rows", r.Rows,
		"sql", r.SQL,
		"fingerprint", r.Fingerprint,
		"trace_id", r.TraceID,
	)
}
