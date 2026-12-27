package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/guosgbin/dblens-mcp/internal/config"
)

// The store remembers the database it was opened for, whichever way the
// config names it. The SQL policy limits statements to that database.
func TestOpenKeepsDefaultDatabase(t *testing.T) {
	dsn := &config.Config{}
	dsn.Source.DSN = "u:p@tcp(127.0.0.1:3306)/Shop"
	fields := &config.Config{}
	fields.Source.Host, fields.Source.User, fields.Source.Database = "127.0.0.1", "u", "hr"
	for _, tc := range []struct {
		name string
		cfg  *config.Config
		want string
	}{{"dsn", dsn, "Shop"}, {"fields", fields, "hr"}} {
		st, err := Open(tc.cfg, nil)
		if err != nil {
			t.Fatalf("%s: Open: %v", tc.name, err)
		}
		if st.Database != tc.want {
			t.Errorf("%s: Database = %q, want %q", tc.name, st.Database, tc.want)
		}
		st.Close()
	}
}

func TestReadQueryTruncatesRows(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer mockDB.Close()

	rows := sqlmock.NewRows([]string{"n"})
	for i := 1; i <= 10; i++ {
		rows.AddRow(i)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT").WillReturnRows(rows)
	mock.ExpectCommit()

	store := &Store{DB: mockDB, MaxRows: 3, Timeout: time.Second}
	got, truncated, err := store.ReadQuery(context.Background(), "SELECT n FROM t")
	if err != nil {
		t.Fatalf("ReadQuery: %v", err)
	}
	if len(got) != 3 || !truncated {
		t.Fatalf("got %d rows, truncated=%v", len(got), truncated)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// JOIN self-joins routinely produce two columns named id; no value may be lost.
func TestReadQueryKeepsDuplicateColumns(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer mockDB.Close()
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT").WillReturnRows(
		sqlmock.NewRows([]string{"id", "id", "name"}).AddRow(1, 2, "x"))
	mock.ExpectCommit()

	store := &Store{DB: mockDB, MaxRows: 10, Timeout: time.Second}
	got, truncated, err := store.ReadQuery(context.Background(), "SELECT a.id, b.id, a.name FROM t a JOIN t b")
	if err != nil || truncated {
		t.Fatalf("ReadQuery: %v truncated=%v", err, truncated)
	}
	if got[0]["id"] != int64(1) || got[0]["id_2"] != int64(2) || got[0]["name"] != "x" {
		t.Fatalf("duplicate columns lost data: %v", got[0])
	}
}

func TestReadQueryReturnsDatabaseError(t *testing.T) {
	mockDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer mockDB.Close()

	mock.ExpectBegin()
	mock.ExpectQuery("SELECT").WillReturnError(context.DeadlineExceeded)
	mock.ExpectRollback()

	store := &Store{DB: mockDB, MaxRows: 10, Timeout: time.Second}
	_, _, err = store.ReadQuery(context.Background(), "SELECT 1")
	if err == nil {
		t.Fatal("expected a timeout error")
	}
}

func TestReadQueryTransaction(t *testing.T) {
	failure := errors.New("fixture failure")
	for _, step := range []string{"exact", "extra", "iteration", "commit"} {
		t.Run(step, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rows := sqlmock.NewRows([]string{"val"}).AddRow([]byte("z")).AddRow([]byte("a"))
			if step == "extra" || step == "iteration" {
				rows.AddRow("extra")
			}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT val FROM t").WillReturnRows(rows).RowsWillBeClosed()
			switch step {
			case "iteration":
				rows.RowError(2, failure)
				mock.ExpectRollback()
			case "commit":
				mock.ExpectCommit().WillReturnError(failure)
			default:
				mock.ExpectCommit()
			}
			st := Store{DB: db, MaxRows: 2, Timeout: time.Second}
			got, truncated, err := st.ReadQuery(t.Context(), "SELECT val FROM t")
			if step == "iteration" || step == "commit" {
				if !errors.Is(err, failure) || got != nil || truncated {
					t.Fatalf("partial result: %v %v %v", got, truncated, err)
				}
			} else if err != nil || len(got) != 2 || got[0]["val"] != "z" || got[1]["val"] != "a" || truncated != (step == "extra") {
				t.Fatalf("%v %v %v", got, truncated, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
