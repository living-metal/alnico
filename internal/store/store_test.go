package store

import (
	"crypto/rand"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/living-metal/alnico/internal/contract"
)

func TestIsolationAndRollback(t *testing.T) {
	dsn := os.Getenv("ALNICO_TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("ALNICO_REQUIRE_DB") == "1" {
			t.Fatal("missing test database")
		}
		t.Skip("set ALNICO_TEST_DATABASE_URL")
	}
	ctx := t.Context()
	conn, e := pgx.Connect(ctx, dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { _ = conn.Close(ctx) }()
	id := rand.Text()
	insert := "insert into alnico.observations(id,record_id,revision,action,payload) values ($1,$1,'r','import','{}')"
	var pgErr *pgconn.PgError
	if _, e = conn.Exec(ctx, insert, id); !errors.As(e, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("unscoped insert: %v", e)
	}
	db := DB{Conn: conn, Scope: contract.Scope{Tenant: id, Account: "demo", Environment: "test", Provider: "synthetic"}}
	e = db.Within(ctx, false, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, insert, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "insert into alnico.runs(id,digest,plan) values($1,$1,'{}')", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "insert into alnico.pages(run_id,ordinal,cursor,result) values($1,1,'','{}')", id); err != nil {
			return err
		}
		if err := Advance(ctx, tx, id, 0); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, insert, id)
		return err
	})
	if !errors.As(e, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("duplicate insert: %v", e)
	}
	for _, acct := range []string{"demo", "other"} {
		db.Scope.Account = acct
		e = db.Within(ctx, false, func(tx pgx.Tx) error {
			var n int
			err := tx.QueryRow(ctx, "select (select count(*) from alnico.runs)+(select count(*) from alnico.pages)+(select count(*) from alnico.observations)+(select count(*) from alnico.checkpoints)").Scan(&n)
			if err != nil {
				return err
			}
			if n != 0 {
				t.Fatal("leaked state", n)
			}
			_, err = tx.Exec(ctx, insert, id)
			return err
		})
		if e != nil {
			t.Fatal(e)
		}
	}
	var n int
	if err := conn.QueryRow(ctx, "select count(*) from alnico.observations").Scan(&n); err != nil || n != 0 {
		t.Fatal("unscoped read", n, err)
	}
}
