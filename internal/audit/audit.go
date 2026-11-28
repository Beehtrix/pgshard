package audit

import (
	"time"
)

const (
	DecisionAllow  = "allow"
	DecisionDeny   = "deny"
	DecisionReject = "reject"

	RouteNone    = "none"
	RouteKeyed   = "keyed"
	RouteScatter = "scatter"
)

// Record is one decision. sql, fingerprint, and trace_id are later steps.
type Record struct {
	Conn        uint64
	Agent       string
	Op          string
	Tables      []string
	Shards      []string
	Route       string
	Decision    string
	Reason      string
	SQLState    string
	Duration    time.Duration
	Rows        int
	SQL         string
	Fingerprint string
	TraceID     string
}

// Outcome is what handleQuery cannot see in the error executeOn returns.
// An empty SQLState means the shard accepted the query.
type Outcome struct {
	SQLState string
	Reason   string
	Rows     int
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
