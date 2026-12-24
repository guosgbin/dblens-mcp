package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type listTablesReq struct {
	After string `json:"after,omitempty" jsonschema_description:"Cursor from the previous page"`
	Limit int    `json:"limit,omitempty" jsonschema_description:"Page size, capped by limits.max_rows"`
}

// tableEntry replaces the bare name list of v0.3 (breaking change, FR-13).
type tableEntry struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Comment string `json:"comment"`
}

type listTablesResp struct {
	Tables                 []tableEntry `json:"tables"`
	NextCursor             any          `json:"next_cursor"`
	HasMore                bool         `json:"has_more"`
	CommentBudgetExhausted bool         `json:"comment_budget_exhausted"`
}

func newListTablesTool() mcp.Tool {
	return mcp.NewTool(string(toolListTables),
		mcp.WithDescription("List tables with type and comment. Use next_cursor as after; limit is capped by limits.max_rows."),
		mcp.WithToolAnnotation(readOnlyToolAnnotation),
		mcp.WithInputSchema[listTablesReq](),
	)
}

func listTables(st *store.Store) mcp.TypedToolHandlerFunc[listTablesReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, req listTablesReq) (*mcp.CallToolResult, error) {
		if req.Limit == 0 {
			req.Limit = st.MaxRows
		}
		if req.Limit < 1 {
			return invalidInput(ctx, "invalid_input", errors.New("limit must be at least 1")), nil
		}
		// The page size is capped by the global row limit; one extra row detects the next page.
		if req.Limit > st.MaxRows {
			req.Limit = st.MaxRows
		}

		query := "SELECT TABLE_NAME, TABLE_TYPE, TABLE_COMMENT FROM information_schema.TABLES " +
			"WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(TABLE_NAME USING utf8mb4) COLLATE utf8mb4_bin > ? " +
			"ORDER BY TABLE_NAME LIMIT ?"
		rows, _, err := st.ReadQueryWithLimit(ctx, req.Limit+1, query, req.After, req.Limit+1)
		if err != nil {
			return dbError(ctx, err), nil
		}

		hasMore := len(rows) > req.Limit
		if hasMore {
			rows = rows[:req.Limit]
		}
		budget := newCommentBudget()
		entries := make([]tableEntry, 0, len(rows))
		for _, row := range rows {
			entries = append(entries, tableEntry{
				Name:    fmt.Sprint(row["TABLE_NAME"]),
				Type:    fmt.Sprint(row["TABLE_TYPE"]),
				Comment: budget.take(stringOrNull(row["TABLE_COMMENT"])),
			})
		}
		var nextCursor any
		if hasMore && len(entries) > 0 {
			nextCursor = entries[len(entries)-1].Name
		}
		return reply(ctx, listTablesResp{
			Tables:                 entries,
			NextCursor:             nextCursor,
			HasMore:                hasMore,
			CommentBudgetExhausted: budget.Exhausted(),
		}), nil
	}
}
