package sqlguard

import "testing"

func TestReadOnlyClassification(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{"SELECT 1", true},
		{"  /* comment */ select * from t", true},
		{"SHOW TABLES", true},
		{"DESCRIBE users", true},
		{"WITH cte AS (SELECT 1) SELECT * FROM cte", true},
		{"UPDATE t SET a=1", false},
		{"DROP TABLE t", false},
		{"SELECT * FROM t INTO OUTFILE '/tmp/x'", false},
		{"SELECT LOAD_FILE('/etc/passwd')", false},
		// EXPLAIN ANALYZE really executes the statement; it is reserved for the explain tool.
		{"EXPLAIN ANALYZE SELECT 1", false},
		{"/* hint */ EXPLAIN ANALYZE SELECT 1", false},
		{"EXPLAIN SELECT analyze_count FROM t", true},
		// MySQL executes "/*! */" bodies, so they must never count as plain comments.
		{`SELECT 1 /*!50000 LOAD_FILE('/etc/passwd') */`, false},
		{`SELECT 1 /*! INTO OUTFILE '/tmp/x' */`, false},
		// MySQL only treats "--" as a comment when a space follows it.
		{"SELECT 1 --1 INTO OUTFILE '/tmp/x'", false},
		// Line breaks between the two words must not hide the pattern.
		{"SELECT 1 INTO\nOUTFILE '/tmp/x'", false},
		// These only mention the patterns inside strings or comments: data, not SQL structure.
		{`SELECT '/*! x'`, true},
		{"SELECT 'INTO OUTFILE'", true},
		{"SELECT 1 -- INTO OUTFILE '/tmp/x'", true},
		{"SELECT 1 /* note: INTO OUTFILE */", true},
		{"EXPLAIN SELECT 'ANALYZE x'", true},
		// Comments are token separators for MySQL: removing them must not glue words together.
		{"SELECT 1 INTO/*x*/OUTFILE '/tmp/x'", false},
		{"SELECT 1 INTO/*!50000*/OUTFILE '/tmp/x'", false},
		{"SELECT/*x*/id FROM t", true},
		{"EXPLAIN SELECT analyze FROM t", true},
	}
	for _, tc := range cases {
		if got := Analyze(tc.sql).IsReadOnly(); got != tc.want {
			t.Errorf("IsReadOnly(%q)=%v, want %v", tc.sql, got, tc.want)
		}
	}
}

func TestMultipleStatements(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{"SELECT 1", false},
		{"SELECT 1;", false},
		{"SELECT 1; DROP TABLE t", true},
		{"-- ; comment\nSELECT 1", false},
		// Semicolons inside string literals are data, not statement separators.
		{"SELECT ';'", false},
		{"SELECT 'a; b'", false},
		{`SELECT 'it''s;'`, false},
		{"SELECT 'a\\';b'", false},
		{"SELECT `a;b`", false},
		{"SELECT 1 # ; comment", false},
		{"SELECT 1 -- ; comment\n", false},
		{"SELECT /* ; */ 1", false},
		// "--x" is not a comment in MySQL, so the semicolon after it is a real separator.
		{"SELECT 1 --x; DROP TABLE t", true},
		// MySQL parses the executable-comment body as SQL, so its semicolon separates too.
		{"SELECT 1 /*!50000 ; DROP TABLE t */", true},
	}
	for _, tc := range cases {
		if got := Analyze(tc.sql).HasMultipleStatements(); got != tc.want {
			t.Errorf("HasMultipleStatements(%q)=%v, want %v", tc.sql, got, tc.want)
		}
	}
}

func TestStripCommentsKeepsStringLiterals(t *testing.T) {
	sql := `SELECT '/* keep */', '-- keep', "a/*b"`
	if got := stripComments(sql); got != sql {
		t.Errorf("StripComments changed a string literal: %q", got)
	}
}

func TestHasExecutableComment(t *testing.T) {
	if !Analyze(`SELECT 1 /*!50000 x */`).HasExecutableComment() {
		t.Error("executable comment was not detected")
	}
	if Analyze(`SELECT 1 /* plain comment */`).HasExecutableComment() {
		t.Error("plain comment was reported as executable")
	}
	if Analyze(`SELECT '/*! x'`).HasExecutableComment() {
		t.Error("string data was reported as an executable comment")
	}
}

// Under NO_BACKSLASH_ESCAPES the server treats a backslash as an ordinary character,
// so a quote after it closes the string where the default parse does not. The guard
// cannot know the server mode, so a check that fails in either parse must reject.
func TestNoBackslashEscapesView(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		// The escape hides the file access from the default parse only.
		{`SELECT 'a\' , LOAD_FILE('/etc/passwd') AS leak`, false},
		{`SELECT 'a\' INTO OUTFILE '/tmp/pwn'`, false},
		{`SELECT "a\" , LOAD_FILE('/etc/passwd')`, false},
		// A plain escaped quote must not reject innocent queries.
		{`SELECT 'it\'s'`, true},
		{`SELECT 'it\'s; fine'`, true},
		{`SELECT 'C:\path'`, true},
	}
	for _, tc := range cases {
		if got := Analyze(tc.sql).IsReadOnly(); got != tc.want {
			t.Errorf("IsReadOnly(%q)=%v, want %v", tc.sql, got, tc.want)
		}
	}
	// An executable comment can also hide behind the escape.
	if !Analyze(`SELECT 'a\' /*!50000 DROP TABLE t */ + 1`).HasExecutableComment() {
		t.Error("executable comment hidden by an escaped quote was not detected")
	}
}

func TestWriteClassificationAndTableName(t *testing.T) {
	if !Analyze("INSERT INTO t VALUES (1)").IsWrite() || Analyze("SELECT 1").IsWrite() {
		t.Fatal("write statement classification is wrong")
	}
	for _, name := range []string{"users", "t_1", "a$b"} {
		if !ValidTableName(name) {
			t.Errorf("valid table name rejected: %s", name)
		}
	}
	for _, name := range []string{"users; DROP TABLE t", "a b", "", "t`x"} {
		if ValidTableName(name) {
			t.Errorf("invalid table name accepted: %s", name)
		}
	}
}
