package store

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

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
