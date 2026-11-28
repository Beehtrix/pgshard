package router

import (
	"errors"
	"fmt"

	"github.com/faranjit/pgshard/internal/query"
	pg_query "github.com/pganalyze/pg_query_go/v6"
)

var (
	ErrNoShardKey     = errors.New("no shard key found in query")
	ErrShardKeyUpdate = errors.New("updating the shard key is not supported")
	ErrCannotScatter  = errors.New("query cannot be scattered across shards")
	ErrCrossShardRead = errors.New("subqueries and CTEs are not supported")
)

type Router struct {
	shardKey   string
	shardCount int
}

func New(shardKey string, shardCount int) *Router {
	return &Router{
		shardKey:   shardKey,
		shardCount: shardCount,
	}
}

// Route picks which shards should run an already parsed statement.
//
// A statement with a shard key lands on one shard. A SELECT without one is
// planned against every shard, so the proxy can fan it out. Writes without a
// key stay rejected: a write to many shards is not atomic.
//
// Subqueries and CTEs are rejected even when the outer statement is keyed.
// The inner query can read rows the key does not own. Allowing a subquery
// that is itself keyed to the same shard is later work.
func (r *Router) Route(stmt *query.Statement) (*Plan, error) {
	if err := rejectCrossShardRead(stmt); err != nil {
		return nil, err
	}

	var (
		key int64
		ok  bool
		n   = stmt.Node
	)

	switch {
	case n.GetInsertStmt() != nil:
		key, ok = r.keyFromInsert(n.GetInsertStmt())
	case n.GetSelectStmt() != nil:
		sel := n.GetSelectStmt()
		key, ok = r.keyFromWhere(sel.GetWhereClause())
		if ok {
			return NewPlan([]int{r.shardFor(key)}), nil
		}
		if err := canScatter(stmt); err != nil {
			return nil, err
		}
		// SELECT 1 has no table. Fanning it out would return one row per shard.
		if len(stmt.Tables) == 0 {
			return scatterPlan([]int{0}, stmt), nil
		}
		return r.allShards(stmt), nil
	case n.GetUpdateStmt() != nil:
		// Changing the key would leave the row on the wrong shard.
		if r.setsShardKey(n.GetUpdateStmt()) {
			return nil, ErrShardKeyUpdate
		}
		key, ok = r.keyFromWhere(n.GetUpdateStmt().GetWhereClause())
	case n.GetDeleteStmt() != nil:
		key, ok = r.keyFromWhere(n.GetDeleteStmt().GetWhereClause())
	}

	if !ok {
		return nil, ErrNoShardKey
	}
	return NewPlan([]int{r.shardFor(key)}), nil
}

func (r *Router) allShards(stmt *query.Statement) *Plan {
	shards := make([]int, r.shardCount)
	for i := range shards {
		shards[i] = i
	}
	return scatterPlan(shards, stmt)
}

// scatterPlan copies the top-level sort and limit. The keyed path does not call this.
func scatterPlan(shards []int, stmt *query.Statement) *Plan {
	p := NewPlan(shards)
	p.Sort = stmt.TopSort
	p.Limit = stmt.TopLimit
	return p
}

func (r *Router) shardFor(key int64) int {
	idx := int(key % int64(r.shardCount))
	if idx < 0 {
		idx += r.shardCount
	}
	return idx
}

func (r *Router) keyFromInsert(ins *pg_query.InsertStmt) (int64, bool) {
	idIndex := -1
	for i, col := range ins.GetCols() {
		if col.GetResTarget().GetName() == r.shardKey {
			idIndex = i
			break
		}
	}
	if idIndex == -1 {
		return 0, false
	}

	lists := ins.GetSelectStmt().GetSelectStmt().GetValuesLists()
	if len(lists) == 0 {
		return 0, false
	}

	values := lists[0].GetList().GetItems()
	if idIndex >= len(values) {
		return 0, false
	}

	return intConst(values[idIndex])
}

// keyFromWhere handles "key = <int>" and "table.key = <int>".
func (r *Router) keyFromWhere(where *pg_query.Node) (int64, bool) {
	expr := where.GetAExpr()
	if expr == nil || len(expr.GetName()) != 1 || expr.GetName()[0].GetString_().GetSval() != "=" {
		return 0, false
	}

	fields := expr.GetLexpr().GetColumnRef().GetFields()
	if len(fields) == 0 || fields[len(fields)-1].GetString_().GetSval() != r.shardKey {
		return 0, false
	}

	return intConst(expr.GetRexpr())
}

func (r *Router) setsShardKey(upd *pg_query.UpdateStmt) bool {
	for _, t := range upd.GetTargetList() {
		if t.GetResTarget().GetName() == r.shardKey {
			return true
		}
	}
	return false
}

func intConst(n *pg_query.Node) (int64, bool) {
	ival := n.GetAConst().GetIval()
	if ival == nil {
		return 0, false
	}
	return int64(ival.GetIval()), true
}

// Concatenating shard results would be silently wrong for these, which is
// worse than an error. ORDER BY and LIMIT are allowed when the top-level
// read accepted them. SortRejected and LimitRejected cover the shapes
// the merge cannot apply, such as ORDER BY lower(name) and LIMIT $1.
// Nested ORDER BY and LIMIT are not seen here. They stay out only
// because subqueries are rejected first.
func canScatter(stmt *query.Statement) error {
	switch {
	case stmt.HasDistinct:
		return fmt.Errorf("%w: DISTINCT", ErrCannotScatter)
	case stmt.HasGroupBy:
		return fmt.Errorf("%w: GROUP BY", ErrCannotScatter)
	case stmt.HasWindow:
		return fmt.Errorf("%w: window functions", ErrCannotScatter)
	case stmt.HasOffset:
		return fmt.Errorf("%w: OFFSET", ErrCannotScatter)
	case stmt.SortRejected:
		return fmt.Errorf("%w: ORDER BY", ErrCannotScatter)
	case stmt.LimitRejected:
		return fmt.Errorf("%w: LIMIT", ErrCannotScatter)
	case stmt.HasSetOp:
		return fmt.Errorf("%w: set operation", ErrCannotScatter)
	case stmt.HasAggregate:
		return fmt.Errorf("%w: aggregates", ErrCannotScatter)
	}
	return nil
}

func rejectCrossShardRead(stmt *query.Statement) error {
	if stmt.HasCTE || stmt.HasSubquery {
		return ErrCrossShardRead
	}
	return nil
}
