// Interface calls that reach the standard library. The Flow IR names these
// targets; the CGF has no summary for them.
package main

import (
	"context"
	"database/sql"
	"io"
	"log"
	"net/http"
	"os"
)

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type store struct{ db querier }

func (s store) one(ctx context.Context, q string) { s.db.QueryRowContext(ctx, q) }

type execer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func exec(ctx context.Context, e execer, q string) { e.ExecContext(ctx, q) }

func execDB(ctx context.Context, db *sql.DB, q string) { exec(ctx, db, q) }

func execTx(ctx context.Context, tx *sql.Tx, q string) { exec(ctx, tx, q) }

type preparer interface {
	Prepare(string) (*sql.Stmt, error)
}

type fake struct{}

func (fake) Prepare(string) (*sql.Stmt, error) { return nil, nil }

func prepare(p preparer, q string) { p.Prepare(q) }

type pinger interface{ Ping() error }

type wrapped struct{ *sql.DB }

func ping(p pinger) { p.Ping() }

// only *log.Logger can be a prefixer
type prefixer interface {
	SetPrefix(string)
	SetFlags(int)
}

func prefix(p prefixer) { p.SetPrefix("x") }

type buffer struct{ b []byte }

func (b *buffer) Write(p []byte) (int, error) {
	b.b = append(b.b, p...)
	return len(p), nil
}

func write(w io.Writer, p []byte) { w.Write(p) }

// http.HandlerFunc only calls its receiver: it is no target
func serve(h http.Handler, w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }

func apply(f func(...any), v string) { f(v) }

func main() {
	ctx := context.Background()
	q := os.Args[1]
	db, err := sql.Open("x", "y")
	if err != nil {
		log.Fatal(err)
	}
	// a *sql.Conn has QueryRowContext too, and never goes into a querier
	conn, _ := db.Conn(ctx)
	conn.QueryRowContext(ctx, q)
	store{db}.one(ctx, q)
	tx, _ := db.Begin()
	execDB(ctx, db, q)
	execTx(ctx, tx, q)
	prepare(db, q)
	prepare(fake{}, q)
	ping(wrapped{db})
	prefix(log.Default())
	write(os.Stdout, []byte(q))
	write(&buffer{}, []byte(q))
	apply(log.Println, q)
	serve(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}), nil, nil)
	serve(http.NewServeMux(), nil, nil)
}
