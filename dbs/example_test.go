package dbs_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/rcnd-labs/rcnd-go/ctxs"
	"github.com/rcnd-labs/rcnd-go/dbs"

	_ "modernc.org/sqlite" // 예제 전용 드라이버. 라이브러리 코드는 드라이버를 import 하지 않는다.
)

type exampleUser struct {
	ID   int64
	Name string
	Age  int
}

func Example() {
	// 사용처가 만든 *sql.DB 를 감싼다. (설정 파일로 열려면 dbs.LoadConfig 와 dbs.Open 을 쓴다)
	sqlDB, err := sql.Open("sqlite", "file:dbs_example?mode=memory&cache=shared")
	if err != nil {
		panic(err)
	}
	defer sqlDB.Close()
	db := dbs.New(sqlDB)

	// 요청 컨텍스트: request_id 가 쿼리 로그에 남는다.
	ctx := ctxs.WithRequestID(context.Background(), "req-1")

	dbs.Exec(ctx, db, `CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, age INTEGER)`, nil)

	// 트랜잭션: fn 이 nil 을 반환하면 커밋하고, 오류를 반환하거나 panic 하면 롤백한다.
	// fn 안에서는 같은 ctx 로 호출하는 것만으로 트랜잭션에 참여한다.
	err = dbs.RunTx(ctx, db, func(ctx context.Context) error {
		for _, u := range []exampleUser{{Name: "kim", Age: 30}, {Name: "lee", Age: 25}} {
			if _, err := dbs.Insert(ctx, db, "INSERT INTO users (name, age) VALUES (:name, :age)", u); err != nil {
				return err
			}
		}
		return nil
	})
	fmt.Println("tx:", err)

	// :name 파라미터 바인딩, 슬라이스는 IN 목록으로 펼쳐진다. 결과는 구조체로 매핑된다.
	users, err := dbs.Select[exampleUser](ctx, db,
		"SELECT id, name, age FROM users WHERE age IN (:ages) ORDER BY id",
		dbs.P{"ages": []int{25, 30}})
	fmt.Println(len(users), users[0].Name, users[1].Name, err)

	// SelectOne 은 정확히 한 건을 요구한다. 없으면 ErrNotFound 이다.
	_, err = dbs.SelectOne[exampleUser](ctx, db, "SELECT id, name, age FROM users WHERE id = :id", dbs.P{"id": 99})
	fmt.Println(errors.Is(err, dbs.ErrNotFound))
	// Output:
	// tx: <nil>
	// 2 kim lee <nil>
	// true
}
