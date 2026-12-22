package store

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestTypedResultColumns(t *testing.T) {
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now().UTC()
	const decimal = "12345678901234567890.12345678"
	rows := sqlmock.NewRowsWithColumnDefinition(sqlmock.NewColumn("id").OfType("BIGINT", int64(0)), sqlmock.NewColumn("id_2").OfType("DECIMAL", ""), sqlmock.NewColumn("id").OfType("BLOB", []byte{}), sqlmock.NewColumn("empty").OfType("VARCHAR", ""), sqlmock.NewColumn("timestamp").OfType("DATETIME", now), sqlmock.NewColumn("null"), sqlmock.NewColumn("unknown")).AddRow(int64(1<<54+1), []byte(decimal), []byte("abc"), "", now, nil, []byte("opaque"))
	m.ExpectBegin()
	m.ExpectQuery("SELECT").WillReturnRows(rows)
	m.ExpectCommit()
	st := Store{DB: db, Timeout: time.Second, MaxRows: 1}
	got, trunc, err := st.ReadQuery(t.Context(), "SELECT ...")
	if err != nil || trunc || len(got) != 1 {
		t.Fatal(got, trunc, err)
	}
	for k, want := range map[string]any{"id": int64(1<<54 + 1), "id_2": decimal, "id_3": "abc", "empty": "", "timestamp": now, "null": nil, "unknown": "opaque"} {
		if v, ok := got[0][k]; !ok || v != want {
			t.Errorf("%s: got %v want %v", k, v, want)
		}
	}
}
