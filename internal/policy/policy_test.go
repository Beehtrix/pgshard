package policy

import (
	"errors"
	"strings"
	"testing"

	"github.com/faranjit/pgshard/internal/config"
	"github.com/faranjit/pgshard/internal/query"
)

func testPolicy() *Policy {
	return New([]config.AgentConfig{
		{ID: "-", Operations: []string{"SELECT"}, Tables: []string{"users"}},
		{ID: "reader", Operations: []string{"SELECT"}, Tables: []string{"users"}},
		{ID: "billing-bot", Operations: []string{"SELECT", "INSERT"}, Tables: []string{"users", "orders"}},
		{ID: "admin-bot", Operations: []string{Wildcard}, Tables: []string{Wildcard}},
	})
}

func TestCheck(t *testing.T) {
	p := testPolicy()

	tests := []struct {
		agent string
		sql   string
		want  error // nil means allowed
	}{
		{"reader", "SELECT * FROM users WHERE id = 4", nil},
		{"reader", "INSERT INTO users (id, name) VALUES (4, 'a')", ErrOperation},
		{"reader", "SELECT * FROM orders WHERE id = 4", ErrTable},
		{"billing-bot", "INSERT INTO orders (id) VALUES (4)", nil},
		{"billing-bot", "DELETE FROM users WHERE id = 4", ErrOperation},
		{"billing-bot", "SELECT * FROM users JOIN orders ON users.id = orders.user_id", nil},
		{"billing-bot", "SELECT * FROM users JOIN secrets ON users.id = secrets.user_id", ErrTable},
		{"admin-bot", "DELETE FROM anything WHERE id = 1", nil},
		{"admin-bot", "TRUNCATE users", ErrOperation},
		{"ghost", "SELECT * FROM users WHERE id = 4", ErrUnknownAgent},
		{"-", "SELECT * FROM users WHERE id = 4", nil},
		{"-", "INSERT INTO users (id, name) VALUES (4, 'a')", ErrOperation},
		{"reader", "SELECT (SELECT secret FROM secrets LIMIT 1) FROM users WHERE id = 4", ErrTable},
		{"reader", "SELECT * FROM users WHERE id IN (SELECT 1 FROM secrets)", ErrTable},
		{"reader", "WITH users AS (SELECT * FROM secrets) SELECT * FROM users WHERE id = 4", ErrCTE},
		{"reader", "SELECT pg_read_file('/etc/passwd')", ErrFunction},
		{"reader", "INSERT INTO users (id, name) VALUES (4, (SELECT secret FROM secrets))", ErrOperation},
		{"billing-bot", "INSERT INTO users (id, name) VALUES (4, (SELECT secret FROM secrets))", ErrTable},
		{"reader", "SELECT now()", nil},
		{"reader", "SELECT current_setting('pgshard.agent_id')", nil},
		{"reader", "SELECT current_setting('PGSHARD.agent_id')", nil},
		{"reader", "SELECT current_setting('data_directory')", ErrFunction},
		{"admin-bot", "SELECT current_setting('data_directory')", ErrFunction},
		{"reader", "SELECT extract(year FROM now())", ErrFunction},
		{"admin-bot", "SELECT pg_read_file('/etc/passwd')", ErrFunction},
	}

	for _, tt := range tests {
		stmt, err := query.Parse(tt.sql)
		if err != nil {
			t.Fatalf("%q: parse: %v", tt.sql, err)
		}

		err = p.Check(tt.agent, stmt)
		switch {
		case tt.want == nil && err != nil:
			t.Errorf("%s / %q: denied, want allowed: %v", tt.agent, tt.sql, err)
		case tt.want != nil && !errors.Is(err, tt.want):
			t.Errorf("%s / %q: got %v, want %v", tt.agent, tt.sql, err, tt.want)
		}
	}
}

// An agent listed with no operations is denied everything, not allowed
// everything.
func TestEmptyListsDenyEverything(t *testing.T) {
	p := New([]config.AgentConfig{{ID: "empty"}})

	stmt, err := query.Parse("SELECT * FROM users WHERE id = 4")
	if err != nil {
		t.Fatal(err)
	}

	if err := p.Check("empty", stmt); !errors.Is(err, ErrOperation) {
		t.Errorf("got %v, want %v", err, ErrOperation)
	}
}

func TestDisabledPolicyAllowsEverything(t *testing.T) {
	p := New(nil)

	stmt, err := query.Parse("DELETE FROM users WHERE id = 4")
	if err != nil {
		t.Fatal(err)
	}

	if err := p.Check("ghost", stmt); err != nil {
		t.Errorf("governance is off, want allowed, got %v", err)
	}
}

func TestCurrentSettingErrorNamesTheRule(t *testing.T) {
	p := testPolicy()
	stmt, err := query.Parse("SELECT current_setting('data_directory')")
	if err != nil {
		t.Fatal(err)
	}
	err = p.Check("reader", stmt)
	if !errors.Is(err, ErrFunction) {
		t.Fatalf("got %v, want %v", err, ErrFunction)
	}
	want := "current_setting: only pgshard.* settings are allowed"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("got %q, want it to contain %q", err, want)
	}
}
