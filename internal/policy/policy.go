package policy

import (
	"errors"
	"fmt"
	"strings"

	"github.com/faranjit/pgshard/internal/config"
	"github.com/faranjit/pgshard/internal/query"
)

// Wildcard allows every operation or every table, depending on the list it appears in.
const Wildcard = "*"

var (
	ErrUnknownAgent = errors.New("agent is not allowed to use this proxy")
	ErrOperation    = errors.New("operation not allowed for this agent")
	ErrTable        = errors.New("table not allowed for this agent")
	ErrFunction     = errors.New("function not allowed for this agent")
	ErrCTE          = errors.New("WITH clauses are not allowed")
)

// Built-in functions the policy allows. Applies to every agent, including
// those with operations: ["*"] and tables: ["*"]. A per-agent functions
// list in YAML would be the way to loosen this. coalesce is not here:
// it parses as CoalesceExpr, not FuncCall, so the walker never sees it.
var allowedFuncs = map[string]bool{
	"count":           true,
	"sum":             true,
	"min":             true,
	"max":             true,
	"avg":             true,
	"now":             true,
	"lower":           true,
	"upper":           true,
	"current_setting": true,
}

type Policy struct {
	agents map[string]config.AgentConfig
}

func New(agents []config.AgentConfig) *Policy {
	byID := make(map[string]config.AgentConfig, len(agents))
	for _, a := range agents {
		byID[a.ID] = a
	}

	return &Policy{agents: byID}
}

// Enabled reports whether any agents are configured. No agents means
// governance is off and every query is allowed.
func (p *Policy) Enabled() bool {
	return len(p.agents) > 0
}

// Check returns nil if the agent may run the statement, or an error explaining
// the first reason it may not.
//
// Known gap: table and function checks use the bare name, so a policy
// allowing "users" also allows "other_schema.users", and "lower" also
// allows "myschema.lower".
func (p *Policy) Check(agentID string, stmt *query.Statement) error {
	// If no agents are configure, I assume the governance is off and every query is allowed.
	if !p.Enabled() {
		return nil
	}

	agent, ok := p.agents[agentID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownAgent, agentID)
	}

	if stmt.Op == query.OpOther {
		return fmt.Errorf("%w: this statement type is not supported", ErrOperation)
	}

	if !listed(agent.Operations, string(stmt.Op)) {
		return fmt.Errorf("%w: %s", ErrOperation, stmt.Op)
	}

	if stmt.HasCTE {
		return ErrCTE
	}

	for _, fn := range stmt.Funcs {
		if !allowedFuncs[fn] {
			return fmt.Errorf("%w: %s", ErrFunction, fn)
		}
	}

	if stmt.HasNonConstSetting || !pgshardSettingsOnly(stmt.SettingKeys) {
		return fmt.Errorf("%w: current_setting: only pgshard.* settings are allowed", ErrFunction)
	}

	for _, table := range stmt.Tables {
		if !listed(agent.Tables, table) {
			return fmt.Errorf("%w: %s", ErrTable, table)
		}
	}

	return nil
}

func listed(list []string, want string) bool {
	for _, item := range list {
		if item == Wildcard || strings.EqualFold(item, want) {
			return true
		}
	}
	return false
}

func pgshardSettingsOnly(keys []string) bool {
	const prefix = "pgshard."
	for _, k := range keys {
		if len(k) < len(prefix) || !strings.EqualFold(k[:len(prefix)], prefix) {
			return false
		}
	}
	return true
}
