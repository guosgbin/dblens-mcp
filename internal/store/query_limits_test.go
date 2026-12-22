package store

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestQueryEarlyCloseAndInterruptedRead(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
	}{{"close", errors.New("close failed")}, {"cancel", context.Canceled}, {"timeout", context.DeadlineExceeded}} {
		t.Run(tc.name, func(t *testing.T) {
			db, m, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			rows := sqlmock.NewRows([]string{"n"}).AddRow(1).AddRow(2).AddRow(3).AddRow(4)
			if tc.name == "close" {
				rows.CloseError(tc.cause)
			} else {
				rows.RowError(2, tc.cause)
			}
			m.ExpectBegin()
			m.ExpectQuery("SELECT n FROM t").WillReturnRows(rows).RowsWillBeClosed()
			m.ExpectRollback()
			st := Store{DB: db, Timeout: time.Second}
			got, trunc, err := st.ReadQueryWithLimit(t.Context(), 2, "SELECT n FROM t")
			if !errors.Is(err, tc.cause) || got != nil || trunc {
				t.Errorf("got %v %v %v, want %v", got, trunc, err, tc.cause)
			}
			if err := m.ExpectationsWereMet(); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestQueryDeadlines(t *testing.T) {
	for _, parent := range []time.Duration{time.Second, 3 * time.Second} {
		t.Run(parent.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, _, err := sqlmock.New()
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				db.SetMaxOpenConns(1)
				held, err := db.Conn(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer held.Close()
				st := Store{DB: db, Timeout: 1500 * time.Millisecond}
				ctx, cancel := context.WithTimeout(t.Context(), parent)
				defer cancel()
				start := time.Now()
				_, _, err = st.ReadQueryWithLimit(ctx, 1, "SELECT n FROM t")
				if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != min(parent, st.Timeout) {
					t.Fatalf("deadline: %v %v", time.Since(start), err)
				}
			})
		})
	}
}
