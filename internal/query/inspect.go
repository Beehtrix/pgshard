package query

import (
	"strings"

	pg_query "github.com/pganalyze/pg_query_go/v6"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Names the walker treats as aggregates. The parse tree has no catalog, so
// count(id) looks like any other FuncCall.
var aggregateFuncs = map[string]bool{
	"count":      true,
	"sum":        true,
	"avg":        true,
	"min":        true,
	"max":        true,
	"stddev":     true,
	"variance":   true,
	"array_agg":  true,
	"string_agg": true,
	"bool_and":   true,
	"bool_or":    true,
	"json_agg":   true,
	"jsonb_agg":  true,
}

func inspect(stmt *Statement) {
	walk(stmt.Node, func(m proto.Message) {
		switch x := m.(type) {
		case *pg_query.RangeVar:
			stmt.Tables = append(stmt.Tables, relation(x)...)
		case *pg_query.FuncCall:
			if name, ok := funcName(x); ok {
				stmt.Funcs = append(stmt.Funcs, name)
				if aggregateFuncs[name] {
					stmt.HasAggregate = true
				}
				if name == "current_setting" {
					recordSetting(stmt, x)
				}
			}
			if x.GetAggStar() || x.GetAggDistinct() || x.GetAggFilter() != nil ||
				len(x.GetAggOrder()) > 0 || x.GetAggWithinGroup() {
				stmt.HasAggregate = true
			}
			if x.GetOver() != nil {
				stmt.HasWindow = true
			}
		case *pg_query.SelectStmt:
			if len(x.GetDistinctClause()) > 0 {
				stmt.HasDistinct = true
			}
			if len(x.GetGroupClause()) > 0 || x.GetHavingClause() != nil {
				stmt.HasGroupBy = true
			}
			if len(x.GetWindowClause()) > 0 {
				stmt.HasWindow = true
			}
			if x.GetLimitOffset() != nil {
				stmt.HasOffset = true
			}
			if x.GetOp() != pg_query.SetOperation_SETOP_NONE &&
				x.GetOp() != pg_query.SetOperation_SET_OPERATION_UNDEFINED {
				stmt.HasSetOp = true
			}
		case *pg_query.WithClause, *pg_query.CommonTableExpr:
			stmt.HasCTE = true
		case *pg_query.SubLink, *pg_query.RangeSubselect:
			stmt.HasSubquery = true
		}
	})
	stmt.Tables = sortedUnique(stmt.Tables)
	stmt.Funcs = sortedUnique(stmt.Funcs)
}

func funcName(fc *pg_query.FuncCall) (string, bool) {
	names := fc.GetFuncname()
	if len(names) == 0 {
		return "", false
	}
	// Last name only, so myschema.lower looks like lower.
	return strings.ToLower(names[len(names)-1].GetString_().GetSval()), true
}

func recordSetting(stmt *Statement, fc *pg_query.FuncCall) {
	args := fc.GetArgs()
	if len(args) == 0 {
		stmt.HasNonConstSetting = true
		return
	}
	sval := args[0].GetAConst().GetSval()
	if sval == nil {
		stmt.HasNonConstSetting = true
		return
	}
	stmt.SettingKeys = append(stmt.SettingKeys, sval.GetSval())
}

func walk(msg proto.Message, fn func(proto.Message)) {
	if msg == nil {
		return
	}
	m := msg.ProtoReflect()
	if !m.IsValid() {
		return
	}
	fn(msg)
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList() && fd.Kind() == protoreflect.MessageKind:
			list := v.List()
			for i := 0; i < list.Len(); i++ {
				walk(list.Get(i).Message().Interface(), fn)
			}
		case fd.Kind() == protoreflect.MessageKind && !fd.IsMap():
			walk(v.Message().Interface(), fn)
		}
		return true
	})
}
