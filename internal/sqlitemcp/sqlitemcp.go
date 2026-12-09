// SQLite MCP server: one read-only query tool over a database file; the schema is in the tool description.
package sqlitemcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	_ "modernc.org/sqlite"
)

const (
	sqliteMaxRows = 200
	sqliteTimeout = 30 * time.Second
)

func openReadOnly(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, err
	}
	u := filepath.ToSlash(abs)
	if !strings.HasPrefix(u, "/") {
		u = "/" + u
	}
	return sql.Open("sqlite", "file://"+(&url.URL{Path: u}).EscapedPath()+"?mode=ro&_pragma=query_only(1)")
}

func Run(path string) error {
	db, err := openReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	rows, err := db.Query("select sql from sqlite_master where type in ('table', 'view') and sql is not null order by name")
	if err != nil {
		return err
	}
	var schema []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		schema = append(schema, s+";")
	}
	rows.Close()
	srv := mcp.NewServer(&mcp.Implementation{Name: filepath.Base(path), Version: "sqlite"}, nil)
	desc := fmt.Sprintf("Run read-only SQLite statements, separated by semicolons. Returns each result as tab-separated rows with a header, at most %d rows each, separated by a blank line. Calls running longer than %s are stopped.\n\nSchema:\n%s", sqliteMaxRows, sqliteTimeout, strings.Join(schema, "\n"))
	srv.AddTool(&mcp.Tool{Name: "query", Description: desc, InputSchema: map[string]any{
		"type": "object", "properties": map[string]any{"sql": map[string]any{"type": "string"}}, "required": []string{"sql"}}},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args struct {
				SQL string `json:"sql"`
			}
			json.Unmarshal(req.Params.Arguments, &args)
			ctx, cancel := context.WithTimeout(ctx, sqliteTimeout)
			defer cancel()
			text, err := sqliteQuery(ctx, db, args.SQL)
			if err != nil {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}, IsError: true}, nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
		})
	return srv.Run(context.Background(), &mcp.StdioTransport{})
}

// sqliteQuery runs each ;-separated statement and returns every result, separated by a blank line.
func sqliteQuery(ctx context.Context, db *sql.DB, q string) (string, error) {
	var out []string
	for _, s := range splitSQL(q) {
		text, err := sqliteStatement(ctx, db, s)
		if err != nil {
			return "", fmt.Errorf("%s: %w", s, err)
		}
		out = append(out, text)
	}
	if len(out) == 0 {
		return "", fmt.Errorf("no SQL statement")
	}
	return strings.Join(out, "\n"), nil
}

// splitSQL splits on semicolons outside quotes and -- comments.
func splitSQL(q string) []string {
	var out []string
	var quote byte
	start := 0
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	for i := 0; i < len(q); i++ {
		c := q[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '-' && i+1 < len(q) && q[i+1] == '-':
			for i < len(q) && q[i] != '\n' {
				i++
			}
		case c == ';':
			add(q[start:i])
			start = i + 1
		}
	}
	add(q[start:])
	return out
}

func sqliteStatement(ctx context.Context, db *sql.DB, q string) (string, error) {
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var b strings.Builder
	b.WriteString(strings.Join(cols, "\t") + "\n")
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	flat := strings.NewReplacer("\t", " ", "\n", " ")
	for n := 0; rows.Next(); n++ {
		if n == sqliteMaxRows {
			fmt.Fprintf(&b, "... truncated at %d rows\n", sqliteMaxRows)
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return "", err
		}
		cells := make([]string, len(vals))
		for i, v := range vals {
			switch v := v.(type) {
			case nil:
				cells[i] = "NULL"
			case []byte:
				cells[i] = flat.Replace(string(v))
			default:
				cells[i] = flat.Replace(fmt.Sprint(v))
			}
		}
		b.WriteString(strings.Join(cells, "\t") + "\n")
	}
	return b.String(), rows.Err()
}
