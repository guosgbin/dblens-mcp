package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/guosgbin/dblens-mcp/internal/store"
	"github.com/mark3labs/mcp-go/mcp"
)

type schemaContextReq struct {
	Tables    []string `json:"tables,required" jsonschema_description:"Table names to fetch in one call"`
	MaxTables *int     `json:"max_tables,omitempty" jsonschema_description:"Max tables per call, default 8, capped at 8; 0 or negative is rejected"`
}

// schemaColumn is the one column shape shared by get_schema_context and
// describe_table, so clients learn a single representation.
type schemaTableContext struct {
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Comment string         `json:"comment"`
	Engine  string         `json:"engine"`
	Columns []schemaColumn `json:"columns"`
}

type schemaContextResp struct {
	Tables                 []schemaTableContext `json:"tables"`
	Missing                []string             `json:"missing"`
	Truncated              bool                 `json:"truncated"`
	CommentBudgetExhausted bool                 `json:"comment_budget_exhausted"`
}

const contextTableLimit = 8

// Table names are matched case-insensitively by lowering both sides: MySQL 8
// information_schema name columns are utf8mb3_bin, so a plain IN (?) with the
// requested spelling misses case variants. The CONVERT to utf8mb4 keeps the
// comparison lossless when an argument carries 4-byte runes (an utf8mb3 column
// would refuse them with MySQL 3854 instead of returning no match); the Go side
// re-normalizes to lowercase for dedupe and the missing list the same way.
var schemaContextTablesQuery = "SELECT TABLE_NAME, TABLE_TYPE, TABLE_COMMENT, ENGINE " +
	"FROM information_schema.TABLES " +
	"WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(TABLE_NAME) USING utf8mb4) IN (%s)"

var schemaContextColumnsQuery = "SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_KEY, EXTRA, COLUMN_COMMENT " +
	"FROM information_schema.COLUMNS " +
	"WHERE TABLE_SCHEMA = DATABASE() AND CONVERT(LOWER(TABLE_NAME) USING utf8mb4) IN (%s) " +
	"ORDER BY TABLE_NAME, ORDINAL_POSITION"

func newSchemaContextTool() mcp.Tool {
	return mcp.NewTool(string(toolSchemaContext),
		mcp.WithDescription("Get compact structure for up to 8 tables in one call: type, comment, engine and columns with comments. Tables not found are reported in missing instead of failing."),
		mcp.WithToolAnnotation(readOnlyToolAnnotation),
		mcp.WithInputSchema[schemaContextReq](),
	)
}

func schemaContext(st *store.Store) mcp.TypedToolHandlerFunc[schemaContextReq] {
	return func(ctx context.Context, _ mcp.CallToolRequest, req schemaContextReq) (*mcp.CallToolResult, error) {
		names, truncated, err := selectContextTables(req)
		if err != nil {
			return invalidInput(ctx, "invalid_input", err), nil
		}
		budget := newCommentBudget()
		byLower, order, err := fetchContextTables(ctx, st, names, budget)
		if err != nil {
			return dbError(ctx, err), nil
		}
		if err := attachContextColumns(ctx, st, names, byLower, budget); err != nil {
			return dbError(ctx, err), nil
		}
		return reply(ctx, schemaContextResp{
			Tables:                 orderedContextTables(byLower, order),
			Missing:                missingContextTables(names, byLower),
			Truncated:              truncated,
			CommentBudgetExhausted: budget.Exhausted(),
		}), nil
	}
}

// selectContextTables validates the input, caps the list at contextTableLimit and
// collapses case-variant spellings, preserving first-seen order and original spelling.
func selectContextTables(req schemaContextReq) ([]string, bool, error) {
	if len(req.Tables) == 0 {
		return nil, false, errors.New("tables is required")
	}
	for _, name := range req.Tables {
		if !ValidIdentifier(name) {
			return nil, false, fmt.Errorf("invalid table name: %q", name)
		}
	}
	maxTables := contextTableLimit
	if req.MaxTables != nil {
		maxTables = *req.MaxTables
		if maxTables < 1 {
			return nil, false, errors.New("max_tables must be at least 1")
		}
	}
	if maxTables > contextTableLimit {
		maxTables = contextTableLimit
	}
	truncated := len(req.Tables) > maxTables
	selected := req.Tables
	if truncated {
		selected = selected[:maxTables]
	}
	names := make([]string, 0, len(selected))
	seen := make(map[string]struct{}, len(selected))
	for _, name := range selected {
		lower := strings.ToLower(name)
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		names = append(names, name)
	}
	return names, truncated, nil
}

// fetchContextTables runs the TABLES side of the two IN queries and indexes the
// result by lowercase name; order preserves returned-row sequence for the response.
func fetchContextTables(ctx context.Context, st *store.Store, names []string, budget *commentBudget) (map[string]*schemaTableContext, []string, error) {
	tableRows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit,
		fmt.Sprintf(schemaContextTablesQuery, placeholders(len(names))), lowerArgs(names)...)
	if err != nil {
		return nil, nil, err
	}
	byLower := make(map[string]*schemaTableContext, len(tableRows))
	order := make([]string, 0, len(tableRows))
	for _, row := range tableRows {
		name := fmt.Sprint(row["TABLE_NAME"])
		lower := strings.ToLower(name)
		if _, dup := byLower[lower]; dup {
			continue
		}
		byLower[lower] = &schemaTableContext{
			Name:    name,
			Type:    fmt.Sprint(row["TABLE_TYPE"]),
			Comment: budget.take(stringOrNull(row["TABLE_COMMENT"])),
			Engine:  stringOrNull(row["ENGINE"]),
			Columns: []schemaColumn{},
		}
		order = append(order, lower)
	}
	return byLower, order, nil
}

// attachContextColumns runs the COLUMNS query and appends each column to its
// lowercase-matched table context.
func attachContextColumns(ctx context.Context, st *store.Store, names []string, byLower map[string]*schemaTableContext, budget *commentBudget) error {
	colRows, _, err := st.ReadQueryWithLimit(ctx, metadataRowLimit,
		fmt.Sprintf(schemaContextColumnsQuery, placeholders(len(names))), lowerArgs(names)...)
	if err != nil {
		return err
	}
	for _, row := range colRows {
		tc, ok := byLower[strings.ToLower(fmt.Sprint(row["TABLE_NAME"]))]
		if !ok {
			continue
		}
		tc.Columns = append(tc.Columns, schemaColumn{
			Name:     fmt.Sprint(row["COLUMN_NAME"]),
			Type:     fmt.Sprint(row["COLUMN_TYPE"]),
			Nullable: fmt.Sprint(row["IS_NULLABLE"]) == "YES",
			Default:  row["COLUMN_DEFAULT"],
			Key:      fmt.Sprint(row["COLUMN_KEY"]),
			Extra:    fmt.Sprint(row["EXTRA"]),
			Comment:  budget.take(stringOrNull(row["COLUMN_COMMENT"])),
		})
	}
	return nil
}

// lowerArgs binds requested table names for the LOWER(TABLE_NAME) IN (...) queries.
func lowerArgs(names []string) []any {
	args := make([]any, len(names))
	for i, name := range names {
		args[i] = strings.ToLower(name)
	}
	return args
}

// missingContextTables diffs the deduped request list against returned rows;
// missing entries echo the originally requested spelling.
func missingContextTables(names []string, byLower map[string]*schemaTableContext) []string {
	missing := []string{}
	for _, name := range names {
		if _, ok := byLower[strings.ToLower(name)]; !ok {
			missing = append(missing, name)
		}
	}
	return missing
}

func orderedContextTables(byLower map[string]*schemaTableContext, order []string) []schemaTableContext {
	tables := make([]schemaTableContext, 0, len(order))
	for _, lower := range order {
		tables = append(tables, *byLower[lower])
	}
	return tables
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}
