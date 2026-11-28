package query

import (
	pg_query "github.com/pganalyze/pg_query_go/v6"
)

// SortKey is one ORDER BY item with the Postgres defaults already applied.
// Column is the parse tree's spelling. Do not lowercase it.
type SortKey struct {
	Column     string
	Desc       bool
	NullsFirst bool
}

func readTopSelect(stmt *Statement) {
	sel := stmt.Node.GetSelectStmt()
	if sel == nil {
		return
	}
	readSort(stmt, sel)
	readLimit(stmt, sel)
}

func readSort(stmt *Statement, sel *pg_query.SelectStmt) {
	clause := sel.GetSortClause()
	if len(clause) == 0 {
		return
	}

	keys := make([]SortKey, 0, len(clause))
	for _, item := range clause {
		key, ok := sortKey(item.GetSortBy())
		if !ok {
			stmt.SortRejected = true
			return // do not keep keys that came before the bad one
		}
		keys = append(keys, key)
	}

	stmt.TopSort = keys
}

func sortKey(sb *pg_query.SortBy) (SortKey, bool) {
	if sb == nil || sb.GetSortbyDir() == pg_query.SortByDir_SORTBY_USING {
		return SortKey{}, false
	}

	column, ok := columnName(sb.GetNode())
	if !ok {
		return SortKey{}, false
	}

	desc := sb.GetSortbyDir() == pg_query.SortByDir_SORTBY_DESC
	nullsFirst := desc // ASC and the default direction mean NULLS LAST

	switch sb.GetSortbyNulls() {
	case pg_query.SortByNulls_SORTBY_NULLS_FIRST:
		nullsFirst = true
	case pg_query.SortByNulls_SORTBY_NULLS_LAST:
		nullsFirst = false
	}

	return SortKey{Column: column, Desc: desc, NullsFirst: nullsFirst}, true
}

// columnName accepts name or table.name. The star in SELECT * is not a column here.
func columnName(n *pg_query.Node) (string, bool) {
	ref := n.GetColumnRef()
	if ref == nil {
		return "", false
	}

	fields := ref.GetFields()
	if len(fields) == 0 || len(fields) > 2 {
		return "", false
	}

	var name string
	for _, field := range fields {
		s := field.GetString_()
		if s == nil || s.GetSval() == "" {
			return "", false
		}
		name = s.GetSval()
	}

	return name, true
}

func readLimit(stmt *Statement, sel *pg_query.SelectStmt) {
	if sel.GetLimitOption() == pg_query.LimitOption_LIMIT_OPTION_WITH_TIES {
		stmt.LimitRejected = true
		return
	}

	count := sel.GetLimitCount()
	// LIMIT ALL is an A_Const with isnull set, not a missing node.
	// LIMIT NULL has the same shape, so it also means no limit.
	if count == nil || count.GetAConst().GetIsnull() {
		return // no LIMIT, or LIMIT ALL
	}

	ival := count.GetAConst().GetIval()
	if ival == nil {
		stmt.LimitRejected = true // $1, an expression, a float
		return
	}

	n := int64(ival.GetIval())
	if n < 0 {
		stmt.LimitRejected = true
		return
	}

	stmt.TopLimit = n
}
