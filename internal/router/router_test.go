package router

import (
	"errors"
	"slices"
	"testing"

	"github.com/faranjit/pgshard/internal/query"
)

func TestRoute(t *testing.T) {
	r := New("id", 2)

	tests := []struct {
		sql   string
		want  []int
		isErr bool
		err   error
	}{
		{"INSERT INTO users (id, name) VALUES (4, 'a')", []int{0}, false, nil},
		{"INSERT INTO users (id, name) VALUES (7, 'a')", []int{1}, false, nil},
		{"SELECT * FROM users WHERE id = 4", []int{0}, false, nil},
		{"SELECT * FROM users WHERE id = 7", []int{1}, false, nil},
		{"SELECT * FROM users", []int{0, 1}, false, nil},
		{"SELECT 1", []int{0}, false, nil},
		{"SELECT now()", []int{0}, false, nil},
		{"SELECT * FROM users WHERE name = 'a'", []int{0, 1}, false, nil},
		{"SELECT * FROM users WHERE id = 0", []int{0}, false, nil},
		{"SELECT * FROM users WHERE id = 'abc'", []int{0, 1}, false, nil},
		{"SELECT * FROM users WHERE 4 = id", []int{0, 1}, false, nil},          // reversed, currently unhandled
		{"INSERT INTO users (name, id) VALUES ('a', 7)", []int{1}, false, nil}, // column order
		{"SELECT * FROM users WHERE users.id = 7", []int{1}, false, nil},       // qualified column
		{"SELECT * FROM users WHERE id > 7", []int{0, 1}, false, nil},          // not equality, so all shards
		{"SELECT lower(name) FROM users", []int{0, 1}, false, nil},
		{"SELECT count(*) FROM users WHERE id = 4", []int{0}, false, nil}, // keyed, not a fan-out
		{"SELECT * FROM users LIMIT 1", []int{0, 1}, false, nil},
		{"SELECT * FROM users ORDER BY id", []int{0, 1}, false, nil},
		{"SELECT * FROM users FETCH FIRST 1 ROWS ONLY", []int{0, 1}, false, nil},
		{"SELECT count(*) FROM users", nil, true, ErrCannotScatter},
		{"SELECT count(id) FROM users", nil, true, ErrCannotScatter},
		{"SELECT name FROM users GROUP BY name", nil, true, ErrCannotScatter},
		{"SELECT DISTINCT name FROM users", nil, true, ErrCannotScatter},
		{"SELECT name FROM users OFFSET 1", nil, true, ErrCannotScatter},
		{"SELECT row_number() OVER () FROM users", nil, true, ErrCannotScatter},
		{"SELECT * FROM users ORDER BY lower(name)", nil, true, ErrCannotScatter},
		{"SELECT * FROM users ORDER BY 1", nil, true, ErrCannotScatter},
		{"SELECT * FROM users ORDER BY id USING >", nil, true, ErrCannotScatter},
		{"SELECT * FROM users LIMIT $1", nil, true, ErrCannotScatter},
		{"SELECT * FROM users ORDER BY id FETCH FIRST 1 ROWS WITH TIES", nil, true, ErrCannotScatter},
		{"SELECT count(*) + 1 FROM users", nil, true, ErrCannotScatter},
		{"SELECT coalesce(max(id), 0) FROM users", nil, true, ErrCannotScatter},
		{"SELECT * FROM (SELECT count(*) FROM users) x", nil, true, ErrCrossShardRead},
		{"WITH c AS (SELECT count(*) AS n FROM users) SELECT n FROM c", nil, true, ErrCrossShardRead},
		{"SELECT id FROM users UNION ALL SELECT id FROM users", nil, true, ErrCannotScatter},
		{"SELECT (SELECT count(*) FROM users)", nil, true, ErrCrossShardRead},
		{"SELECT (SELECT count(*) FROM users) FROM users WHERE id = 4", nil, true, ErrCrossShardRead},
		{"INSERT INTO users (id, name) VALUES (4, (SELECT max(name) FROM users))", nil, true, ErrCrossShardRead},
		{"UPDATE users SET name = (SELECT max(name) FROM users) WHERE id = 7", nil, true, ErrCrossShardRead},
		{"UPDATE users SET name = 'b' WHERE id = 7", []int{1}, false, nil},
		{"UPDATE users SET name = 'b'", nil, true, ErrNoShardKey},
		{"UPDATE users SET id = 8 WHERE id = 7", nil, true, ErrShardKeyUpdate}, // would orphan the row
		{"DELETE FROM users WHERE id = 4", []int{0}, false, nil},
		{"DELETE FROM users", nil, true, ErrNoShardKey},
		{"TRUNCATE users", nil, true, ErrNoShardKey},
	}

	for _, tt := range tests {
		stmt, err := query.Parse(tt.sql)
		if err != nil {
			t.Fatalf("%q: parse: %v", tt.sql, err)
		}

		got, err := r.Route(stmt)
		if tt.isErr {
			if err == nil {
				t.Errorf("%q: expected error, got shards %v", tt.sql, got.Shards)
			} else if tt.err != nil && !errors.Is(err, tt.err) {
				t.Errorf("%q: got error %v, want %v", tt.sql, err, tt.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error: %v", tt.sql, err)
		} else if !slices.Equal(got.Shards, tt.want) {
			t.Errorf("%q: got shards %v, want %v", tt.sql, got.Shards, tt.want)
		}
	}
}

func TestRouteOrderLimit(t *testing.T) {
	r := New("id", 2)
	tests := []struct {
		sql   string
		sort  []query.SortKey
		limit int64
	}{
		{"SELECT * FROM users", nil, -1},
		{"SELECT * FROM users ORDER BY id DESC LIMIT 5", []query.SortKey{{Column: "id", Desc: true, NullsFirst: true}}, 5},
		{"SELECT * FROM users ORDER BY users.name", []query.SortKey{{Column: "name"}}, -1},
		{"SELECT * FROM users LIMIT ALL", nil, -1},
		{"SELECT * FROM users WHERE id = 4 ORDER BY name LIMIT 5", nil, -1},
	}
	for _, tt := range tests {
		stmt, err := query.Parse(tt.sql)
		if err != nil {
			t.Fatalf("%q: %v", tt.sql, err)
		}
		got, err := r.Route(stmt)
		if err != nil {
			t.Errorf("%q: %v", tt.sql, err)
			continue
		}
		if got.Limit != tt.limit || len(got.Sort) != len(tt.sort) {
			t.Errorf("%q: limit %d sort %#v", tt.sql, got.Limit, got.Sort)
			continue
		}
		for i := range tt.sort {
			if got.Sort[i] != tt.sort[i] {
				t.Errorf("%q: key %d got %#v", tt.sql, i, got.Sort[i])
			}
		}
	}
}

func TestRouteOneShard(t *testing.T) {
	r := New("id", 1)
	stmt, err := query.Parse("SELECT * FROM users")
	if err != nil {
		t.Fatal(err)
	}

	got, err := r.Route(stmt)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(got.Shards, []int{0}) {
		t.Errorf("got shards %v, want [0]", got.Shards)
	}
}
