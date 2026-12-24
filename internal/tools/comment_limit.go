package tools

import (
	"unicode/utf8"
)

// Comment text is capped twice per FR-14: 500 runes per comment and 8000 runes
// cumulative per call. Past exhaustion, later comments are omitted and the tool
// reports comment_budget_exhausted. Name hits never go through the budget:
// identifiers are already bounded by MySQL's own length limit.
const (
	commentSingleMax = 500
	commentTotalMax  = 8000
)

type commentBudget struct {
	remaining int
	done      bool
}

func newCommentBudget() *commentBudget {
	return &commentBudget{
		remaining: commentTotalMax,
	}
}

func (b *commentBudget) take(comment string) string {
	if comment == "" {
		return ""
	}
	if b.done || b.remaining <= 0 {
		b.done = true
		return ""
	}
	text, _ := truncateChars(comment, commentSingleMax)
	n := utf8.RuneCountInString(text)
	if n > b.remaining {
		text, _ = truncateChars(text, b.remaining)
		b.remaining = 0
		b.done = true
		return text
	}
	b.remaining -= n
	return text
}

func (b *commentBudget) Exhausted() bool {
	return b.done
}
