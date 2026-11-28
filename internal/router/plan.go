package router

import "github.com/faranjit/pgshard/internal/query"

// Plan is which shards should run a statement, and how a fan-out merges.
// A keyed statement leaves Sort empty and Limit at -1. One shard applies
// the SQL itself.
type Plan struct {
	Shards []int
	Sort   []query.SortKey // empty means the proxy does not sort
	Limit  int64           // -1 means the proxy does not cut
}

func NewPlan(shards []int) *Plan {
	return &Plan{Shards: shards, Limit: -1}
}
