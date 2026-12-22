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

type listTablesResp struct {
	Tables     []string `json:"tables"`
	NextCursor any      `json:"next_cursor"`
	HasMore    bool     `json:"has_more"`
}

func newListTablesTool() mcp.Tool {
	return mcp.NewTool(string(toolListTables),
		mcp.WithDescription("List table names. Use next_cursor as after; limit is capped by limits.max_rows."),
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

		query := "SELECT TABLE_NAME FROM information_schema.TABLES " +
			"WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME > ? " +
			"ORDER BY TABLE_NAME LIMIT ?"
		rows, _, err := st.ReadQueryWithLimit(ctx, req.Limit+1, query, req.After, req.Limit+1)
		if err != nil {
			return dbError(ctx, err), nil
		}

		hasMore := len(rows) > req.Limit
		if hasMore {
			rows = rows[:req.Limit]
		}
		names := make([]string, 0, len(rows))
		for _, row := range rows {
			names = append(names, fmt.Sprint(row["TABLE_NAME"]))
		}
		var nextCursor any
		if hasMore && len(names) > 0 {
			nextCursor = names[len(names)-1]
		}
		return reply(ctx, listTablesResp{
			Tables:     names,
			NextCursor: nextCursor,
			HasMore:    hasMore,
		}, int64(len(names)), false), nil
	}
}
