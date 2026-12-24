package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type searchSchemaReq struct {
	Keyword string `json:"keyword,required" jsonschema_description:"Keyword matched literally in table names, table comments, column names and column comments"`
	Limit   *int   `json:"limit,omitempty" jsonschema_description:"Max matches, default 30, capped at 100; 0 or negative is rejected"`
}

type schemaSearchMatch struct {
	Table  string `json:"table"`
	Column string `json:"column,omitempty"`
	Hit    string `json:"hit"`
	Text   string `json:"text"`
}

type searchSchemaResp struct {
	Matches                []schemaSearchMatch `json:"matches"`
	Truncated              bool                `json:"truncated"`
	CommentBudgetExhausted bool                `json:"comment_budget_exhausted"`
}

const (
	searchDefaultLimit = 30
	searchMaxLimit     = 100
)

// One UNION segment per target: the hit class is decided by SQL, so it can never
// disagree with the LIKE matching the way a Go-side re-match could (collation vs
// strings.ToLower differ on Unicode). One row is exactly one match, so the limit
// is precise and no dedup is needed. Comment text is capped here at the source.
// Matching lowercases both sides (LOWER(column), keyword pre-lowercased in Go):
// MySQL 8 information_schema name columns are utf8mb3_bin, so a plain LIKE would
// be case-sensitive there. The CONVERT to utf8mb4 keeps a 4-byte keyword (emoji,
// ext-B ideographs) from failing the whole statement with MySQL 3854 — against
// an utf8mb3 catalog it can only miss.
const schemaSearchQuery = "SELECT TABLE_NAME, NULL AS COLUMN_NAME, 'table_name' AS hit_class, TABLE_NAME AS matched_text " +
	"FROM information_schema.TABLES " +
	"WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(TABLE_NAME) USING utf8mb4) LIKE CONCAT('%', ?, '%') " +
	"UNION ALL " +
	"SELECT TABLE_NAME, NULL, 'table_comment', LEFT(TABLE_COMMENT, 500) " +
	"FROM information_schema.TABLES " +
	"WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(TABLE_COMMENT) USING utf8mb4) LIKE CONCAT('%', ?, '%') " +
	"UNION ALL " +
	"SELECT t.TABLE_NAME, c.COLUMN_NAME, 'column_name', c.COLUMN_NAME " +
	"FROM information_schema.TABLES t " +
	"JOIN information_schema.COLUMNS c ON c.TABLE_SCHEMA = t.TABLE_SCHEMA AND c.TABLE_NAME = t.TABLE_NAME " +
	"WHERE t.TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(c.COLUMN_NAME) USING utf8mb4) LIKE CONCAT('%', ?, '%') " +
	"UNION ALL " +
	"SELECT t.TABLE_NAME, c.COLUMN_NAME, 'column_comment', LEFT(c.COLUMN_COMMENT, 500) " +
	"FROM information_schema.TABLES t " +
	"JOIN information_schema.COLUMNS c ON c.TABLE_SCHEMA = t.TABLE_SCHEMA AND c.TABLE_NAME = t.TABLE_NAME " +
	"WHERE t.TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(c.COLUMN_COMMENT) USING utf8mb4) LIKE CONCAT('%', ?, '%') " +
	"ORDER BY TABLE_NAME, COLUMN_NAME, hit_class " +
	"LIMIT ?"

func newSearchSchemaTool() mcp.Tool {
	return mcp.NewTool(string(toolSearchSchema),
		mcp.WithDescription("Search table/column names and their comments for a keyword. Flat matches with a hit type; limit defaults to 30 and caps at 100."),
		mcp.WithToolAnnotation(readOnlyToolAnnotation),
		mcp.WithInputSchema[searchSchemaReq](),
	)
}

func searchSchema(st *store.Store) mcp.TypedToolHandlerFunc[searchSchemaReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, req searchSchemaReq) (*mcp.CallToolResult, error) {
		keyword := strings.TrimSpace(req.Keyword)
		if keyword == "" {
			return invalidInput(ctx, "invalid_input", errors.New("keyword is required")), nil
		}
		limit, err := resolveSearchLimit(req)
		if err != nil {
			return invalidInput(ctx, "invalid_input", err), nil
		}
		pattern := escapeLikePattern(strings.ToLower(keyword))
		rows, truncated, err := fetchSearchRows(ctx, st, pattern, limit)
		if err != nil {
			return dbError(ctx, err), nil
		}
		budget := newCommentBudget()
		matches := mapSearchMatches(rows, budget)
		return reply(ctx, searchSchemaResp{
			Matches:                matches,
			Truncated:              truncated,
			CommentBudgetExhausted: budget.Exhausted(),
		}), nil
	}
}

// resolveSearchLimit defaults to 30, rejects non-positive values and caps at searchMaxLimit.
func resolveSearchLimit(req searchSchemaReq) (int, error) {
	limit := searchDefaultLimit
	if req.Limit != nil {
		limit = *req.Limit
		if limit < 1 {
			return 0, errors.New("limit must be at least 1")
		}
	}
	if limit > searchMaxLimit {
		limit = searchMaxLimit
	}
	return limit, nil
}

// fetchSearchRows runs the single 4-segment UNION query, binding the escaped
// pattern four times; one extra row detects truncation without a second query.
func fetchSearchRows(ctx context.Context, st *store.Store, pattern string, limit int) ([]map[string]any, bool, error) {
	rows, _, err := st.ReadQueryWithLimit(ctx, limit+1, schemaSearchQuery,
		pattern, pattern, pattern, pattern, limit+1)
	if err != nil {
		return nil, false, err
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	return rows, truncated, nil
}

// mapSearchMatches turns rows into flat matches; comment hits go through the
// budget, and table-level hits carry no column field (omitempty).
func mapSearchMatches(rows []map[string]any, budget *commentBudget) []schemaSearchMatch {
	matches := make([]schemaSearchMatch, 0, len(rows))
	for _, row := range rows {
		hit := fmt.Sprint(row["hit_class"])
		text := stringOrNull(row["matched_text"])
		if hit == "table_comment" || hit == "column_comment" {
			text = budget.take(text)
		}
		match := schemaSearchMatch{
			Table: fmt.Sprint(row["TABLE_NAME"]),
			Hit:   hit,
			Text:  text,
		}
		if row["COLUMN_NAME"] != nil {
			match.Column = fmt.Sprint(row["COLUMN_NAME"])
		}
		matches = append(matches, match)
	}
	return matches
}

// escapeLikePattern escapes MySQL LIKE wildcards so the keyword matches literally.
func escapeLikePattern(keyword string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(keyword)
}
