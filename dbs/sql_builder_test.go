package dbs_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/rcnd-labs/rcnd-go/dbs"
)

func ExampleSQLBuilder() {
	status, name := "active", ""

	b := dbs.NewSQLBuilder("/* user.search */ SELECT id, name FROM users")
	b.WhereIf(status != "", "status = :status", dbs.P{"status": status})
	b.WhereIf(name != "", "name LIKE :name", dbs.P{"name": "%" + name + "%"})
	b.OrderBy("created_at DESC").Limit(20).Offset(40)
	sql, params, err := b.Build()

	fmt.Println(sql)
	fmt.Println(params["status"], params["_limit"], params["_offset"], err)
	// Output:
	// /* user.search */ SELECT id, name FROM users WHERE (status = :status) ORDER BY created_at DESC LIMIT :_limit OFFSET :_offset
	// active 20 40 <nil>
}

func TestBuilderBuild(t *testing.T) {
	cases := []struct {
		name   string
		build  func() *dbs.SQLBuilder
		sql    string
		params map[string]any
	}{
		{"base only", func() *dbs.SQLBuilder { return dbs.NewSQLBuilder("SELECT 1") }, "SELECT 1", map[string]any{}},
		{"where and", func() *dbs.SQLBuilder {
			return dbs.NewSQLBuilder("SELECT * FROM t").Where("a = :a", dbs.P{"a": 1}).Where("b = :b OR c = :b", dbs.P{"b": 2})
		}, "SELECT * FROM t WHERE (a = :a) AND (b = :b OR c = :b)", map[string]any{"a": 1, "b": 2}},
		{"where if false", func() *dbs.SQLBuilder {
			return dbs.NewSQLBuilder("SELECT * FROM t").WhereIf(false, "a = :a", dbs.P{"a": 1}).WhereIf(true, "b = 1")
		}, "SELECT * FROM t WHERE (b = 1)", map[string]any{}},
		{"update set", func() *dbs.SQLBuilder {
			return dbs.NewSQLBuilder("UPDATE users").Set("name = :name", dbs.P{"name": "kim"}).SetIf(false, "age = :age", dbs.P{"age": 1}).
				SetIf(true, "email = :email", dbs.P{"email": "e"}).Where("id = :id", dbs.P{"id": 9})
		}, "UPDATE users SET name = :name, email = :email WHERE (id = :id)", map[string]any{"name": "kim", "email": "e", "id": 9}},
		{"add fragments", func() *dbs.SQLBuilder {
			return dbs.NewSQLBuilder("SELECT * FROM a").Add("JOIN b ON b.id = a.id AND b.k = :k", dbs.P{"k": 1}).Where("a.x = 1")
		}, "SELECT * FROM a JOIN b ON b.id = a.id AND b.k = :k WHERE (a.x = 1)", map[string]any{"k": 1}},
		{"order limit offset at end regardless of call order", func() *dbs.SQLBuilder {
			return dbs.NewSQLBuilder("SELECT * FROM t").Limit(10).Offset(0).OrderBy("id").Where("a = 1")
		}, "SELECT * FROM t WHERE (a = 1) ORDER BY id LIMIT :_limit OFFSET :_offset", map[string]any{"_limit": 10, "_offset": 0}},
		{"same name same value allowed", func() *dbs.SQLBuilder {
			return dbs.NewSQLBuilder("SELECT 1").Where("a = :x", dbs.P{"x": 1}).Where("b = :x", dbs.P{"x": 1})
		}, "SELECT 1 WHERE (a = :x) AND (b = :x)", map[string]any{"x": 1}},
		{"condition wrapped for precedence", func() *dbs.SQLBuilder {
			return dbs.NewSQLBuilder("SELECT 1").Where("a = 1 OR b = 2").Where("c = 3")
		}, "SELECT 1 WHERE (a = 1 OR b = 2) AND (c = 3)", map[string]any{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sql, params, err := c.build().Build()
			if err != nil {
				t.Fatal(err)
			}
			if sql != c.sql || !reflect.DeepEqual(params, c.params) {
				t.Fatalf("got  %q %v\nwant %q %v", sql, params, c.sql, c.params)
			}
		})
	}
}

func TestBuilderErrors(t *testing.T) {
	_, _, err := dbs.NewSQLBuilder("SELECT 1").Where("a = :x", dbs.P{"x": 1}).Where("b = :x", dbs.P{"x": 2}).Build()
	if !errors.Is(err, dbs.ErrDuplicateParam) {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := dbs.NewSQLBuilder("SELECT 1").Limit(-1).Build(); err == nil {
		t.Fatal("negative limit must fail")
	}
	if _, _, err := dbs.NewSQLBuilder("SELECT 1").Offset(-1).Build(); err == nil {
		t.Fatal("negative offset must fail")
	}
	// 오류는 체인 중에는 모아 두었다가 Build 에서 반환한다
	b := dbs.NewSQLBuilder("SELECT 1").Limit(-1).Where("a = 1")
	if _, _, err := b.Build(); err == nil {
		t.Fatal("collected error expected")
	}
}

func TestBuilderValuesNeverEnterSQL(t *testing.T) {
	evil := "x'; DROP TABLE users; --"
	sql, params, err := dbs.NewSQLBuilder("SELECT * FROM users").Where("name = :name", dbs.P{"name": evil}).Build()
	if err != nil {
		t.Fatal(err)
	}
	if sql != "SELECT * FROM users WHERE (name = :name)" || params["name"] != evil {
		t.Fatalf("sql = %q", sql)
	}
}

func TestBuilderWithSelect(t *testing.T) {
	db, _ := newTestDB(t)
	seed(t, db)

	search := func(active *bool, minAge int) []string {
		b := dbs.NewSQLBuilder("/* user.search */ SELECT name FROM users")
		b.WhereIf(active != nil, "active = :active", dbs.P{"active": active != nil && *active})
		b.WhereIf(minAge > 0, "age >= :minAge", dbs.P{"minAge": minAge})
		sql, params, err := b.OrderBy("id").Build()
		if err != nil {
			t.Fatal(err)
		}
		names, err := dbs.Select[string](context.Background(), db, sql, params)
		if err != nil {
			t.Fatal(err)
		}
		return names
	}

	yes, no := true, false
	if got := search(nil, 0); !reflect.DeepEqual(got, []string{"kim", "lee", "park"}) {
		t.Fatalf("all = %v", got)
	}
	if got := search(&yes, 0); !reflect.DeepEqual(got, []string{"kim", "park"}) {
		t.Fatalf("active = %v", got)
	}
	if got := search(&no, 0); !reflect.DeepEqual(got, []string{"lee"}) {
		t.Fatalf("inactive = %v", got)
	}
	if got := search(&yes, 35); !reflect.DeepEqual(got, []string{"park"}) {
		t.Fatalf("active and age = %v", got)
	}

	sql, params, _ := dbs.NewSQLBuilder("SELECT name FROM users").OrderBy("id").Limit(1).Offset(1).Build()
	if got, err := dbs.Select[string](context.Background(), db, sql, params); err != nil || !reflect.DeepEqual(got, []string{"lee"}) {
		t.Fatalf("page = %v, err = %v", got, err)
	}

	// UPDATE
	b := dbs.NewSQLBuilder("UPDATE users").Set("age = :age", dbs.P{"age": 77}).Where("id = :id", dbs.P{"id": 1})
	sql, params, _ = b.Build()
	if n, err := dbs.Update(context.Background(), db, sql, params); err != nil || n != 1 {
		t.Fatalf("update = %d, err = %v", n, err)
	}
}
