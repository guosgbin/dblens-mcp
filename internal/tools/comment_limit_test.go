package tools

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCommentBudget(t *testing.T) {
	// Single-comment cap: 500 runes, without counting as budget exhaustion.
	b := newCommentBudget()
	if got := b.take(strings.Repeat("评", 600)); utf8.RuneCountInString(got) != 500 || b.Exhausted() {
		t.Fatalf("single cap: %d runes, exhausted=%v", utf8.RuneCountInString(got), b.Exhausted())
	}

	// Cumulative budget: 16 comments of 500 runes consume exactly 8000; the
	// next take is refused and flips the exhausted flag.
	b = newCommentBudget()
	for i := 0; i < commentTotalMax/commentSingleMax; i++ {
		if got := b.take(strings.Repeat("字", commentSingleMax)); utf8.RuneCountInString(got) != commentSingleMax {
			t.Fatalf("fill %d: %d runes", i, utf8.RuneCountInString(got))
		}
	}
	if b.Exhausted() {
		t.Fatal("exhausted before refusing a comment")
	}
	if got := b.take("x"); got != "" || !b.Exhausted() {
		t.Fatalf("after fill: got %q exhausted=%v", got, b.Exhausted())
	}
	if b.take("later") != "" {
		t.Fatal("post-exhaustion take must stay empty")
	}

	// Empty comments are free and never flip the flag.
	b = newCommentBudget()
	if b.take("") != "" || b.Exhausted() {
		t.Fatal("empty take must be a no-op")
	}
}
