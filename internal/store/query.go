package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/xDarkicex/libravdb/libravdb"
)

// Query execution bounds (§8).
const (
	DefaultQueryLimit    = 100
	MaxQueryLimit        = 1000
	DefaultQueryMaxBytes = 256 * 1024
	DefaultQueryTimeout  = 5 * time.Second
)

// QueryResult is the bounded output of a structured or SQL knowledge query.
type QueryResult struct {
	Collection string           `json:"collection,omitempty"`
	LSN        uint64           `json:"lsn"`
	Count      int              `json:"count"`
	Truncated  bool             `json:"truncated,omitempty"`
	Rows       []map[string]any `json:"rows"`
}

// QueryStructured filters a user-defined collection at lsn with a timeout and
// early-stopping row and byte bounds so large collections do not materialize
// unbounded results in memory.
func (s *Store) QueryStructured(ctx context.Context, colName string, where map[string]any, lsn uint64, limit int, maxBytes int) (*QueryResult, error) {
	limit, maxBytes = normalizeQueryBounds(limit, maxBytes)
	internal := UserCollectionName(strings.TrimPrefix(colName, UserCollectionPrefix))
	col, err := s.db.GetCollection(internal)
	if err != nil {
		return nil, fmt.Errorf("%w: %q", ErrCollectionNotFound, colName)
	}
	runCtx, cancel := context.WithTimeout(ctx, DefaultQueryTimeout)
	defer cancel()

	rows, truncated, err := collectMatchingRowsBounded(runCtx, col, lsn, where, limit, maxBytes)
	if err != nil {
		return nil, err
	}
	return &QueryResult{
		Collection: strings.TrimPrefix(internal, UserCollectionPrefix),
		LSN:        lsn,
		Count:      len(rows),
		Truncated:  truncated,
		Rows:       rows,
	}, nil
}

// QuerySQL validates, rewrites with mandatory AS OF LSN, enforces a SQL row
// limit when absent, and executes a bounded read-only SELECT (§8).
func (s *Store) QuerySQL(ctx context.Context, rawSQL string, lsn uint64, limit int, maxBytes int) (*QueryResult, error) {
	limit, maxBytes = normalizeQueryBounds(limit, maxBytes)
	allowed, err := s.allowedUserCollections(ctx)
	if err != nil {
		return nil, err
	}
	rewritten, err := ValidateAndRewriteSQL(rawSQL, allowed, lsn)
	if err != nil {
		return nil, err
	}
	rewritten = ensureTopLevelLimit(rewritten, limit+1)
	runCtx, cancel := context.WithTimeout(ctx, DefaultQueryTimeout)
	defer cancel()

	res, err := s.db.Query(runCtx, rewritten)
	if err != nil {
		return nil, fmt.Errorf("execute query: %w", err)
	}
	rows, truncated := rowsFromSearchResultsBounded(res, limit, maxBytes)
	return &QueryResult{
		LSN:       lsn,
		Count:     len(rows),
		Truncated: truncated,
		Rows:      rows,
	}, nil
}

func ensureTopLevelLimit(sql string, limit int) string {
	tokens, err := tokenizeSQL(sql)
	if err != nil {
		return sql
	}
	depth := 0
	for _, tok := range tokens {
		depth = updateParenDepth(depth, tok)
		if depth == 0 && tok.kind == tokWord && tok.upper == "LIMIT" {
			return sql
		}
	}
	return fmt.Sprintf("%s LIMIT %d", strings.TrimSpace(sql), limit)
}

func (s *Store) allowedUserCollections(ctx context.Context) (map[string]bool, error) {
	names, err := s.db.ListCollectionsWithContext(ctx)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, name := range names {
		if strings.HasPrefix(name, UserCollectionPrefix) {
			allowed[name] = true
		}
	}
	return allowed, nil
}

func collectMatchingRowsBounded(ctx context.Context, col *libravdb.Collection, lsn uint64, where map[string]any, limit int, maxBytes int) ([]map[string]any, bool, error) {
	rows := make([]map[string]any, 0)
	totalBytes := 2 // "[]"
	truncated := false
	var ctxErr error

	err := col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		if ctx.Err() != nil {
			ctxErr = ctx.Err()
			return false
		}
		row := recordToRow(rec)
		if !matchesWhere(row, where) {
			return true
		}
		if len(rows) >= limit || !appendRowWithinBytes(&rows, row, &totalBytes, maxBytes) {
			truncated = true
			return false
		}
		return true
	})
	if ctxErr != nil {
		return nil, false, ctxErr
	}
	if err != nil {
		return nil, false, err
	}
	sort.Slice(rows, func(i, j int) bool {
		a, _ := rows[i]["id"].(string)
		b, _ := rows[j]["id"].(string)
		return a < b
	})
	return rows, truncated, nil
}

func recordToRow(rec *libravdb.Record) map[string]any {
	row := make(map[string]any, len(rec.Metadata)+1)
	for k, v := range rec.Metadata {
		row[k] = v
	}
	row["id"] = rec.ID
	return row
}

func appendRowWithinBytes(rows *[]map[string]any, row map[string]any, totalBytes *int, maxBytes int) bool {
	raw, err := json.Marshal(row)
	if err != nil {
		return true
	}
	if *totalBytes+len(raw)+1 > maxBytes {
		return false
	}
	*rows = append(*rows, row)
	*totalBytes += len(raw) + 1
	return true
}

func matchesWhere(row map[string]any, where map[string]any) bool {
	for k, want := range where {
		actual, ok := row[k]
		if !ok {
			return false
		}
		if !whereValuesEqual(actual, want) {
			return false
		}
	}
	return true
}

func whereValuesEqual(a any, b any) bool {
	if fa, okA := numericFloat(a); okA {
		if fb, okB := numericFloat(b); okB {
			return fa == fb
		}
	}
	return reflect.DeepEqual(a, b)
}

func numericFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

func rowsFromSearchResultsBounded(res *libravdb.SearchResults, limit int, maxBytes int) ([]map[string]any, bool) {
	if res == nil {
		return []map[string]any{}, false
	}
	rows := make([]map[string]any, 0)
	totalBytes := 2
	for _, r := range res.Results {
		if len(rows) >= limit {
			return rows, true
		}
		row := searchResultToRow(r)
		if !appendRowWithinBytes(&rows, row, &totalBytes, maxBytes) {
			return rows, true
		}
	}
	return rows, false
}

func searchResultToRow(r *libravdb.SearchResult) map[string]any {
	row := make(map[string]any, len(r.Metadata)+1)
	for k, v := range r.Metadata {
		row[k] = v
	}
	if r.ID != "" {
		if _, exists := row["id"]; !exists {
			row["id"] = r.ID
		}
	}
	return row
}

func normalizeQueryBounds(limit int, maxBytes int) (int, int) {
	if limit <= 0 {
		limit = DefaultQueryLimit
	}
	if limit > MaxQueryLimit {
		limit = MaxQueryLimit
	}
	if maxBytes <= 0 {
		maxBytes = DefaultQueryMaxBytes
	}
	return limit, maxBytes
}
