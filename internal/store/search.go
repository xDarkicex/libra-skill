package store

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/xDarkicex/libravdb/libravdb"
)

// SearchHit is one ranked lexical match from nodes or versioned resource_chunks (§6, §10).
type SearchHit struct {
	Kind         string  `json:"kind"` // "node" | "resource"
	ID           string  `json:"id"`
	Title        string  `json:"title,omitempty"`
	ResourceID   string  `json:"resource_id,omitempty"`
	ResourceName string  `json:"resource_name,omitempty"`
	SHA256       string  `json:"sha256,omitempty"`
	Section      string  `json:"section,omitempty"`
	StartLine    int     `json:"start_line,omitempty"`
	EndLine      int     `json:"end_line,omitempty"`
	Snippet      string  `json:"snippet"`
	Score        float64 `json:"score"`
}

// Search executes libraVDB FTS (to_tsvector / websearch_to_tsquery / ts_rank)
// over nodes.instructions and versioned resource_chunks.content at lsn (§6, §10).
func (s *Store) Search(ctx context.Context, query string, lsn uint64, limit int) ([]SearchHit, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchHit{}, nil
	}
	if limit <= 0 {
		limit = 20
	}
	nodeHits, err := s.searchNodesFTS(ctx, q, lsn, limit)
	if err != nil {
		return nil, err
	}
	chunkHits, err := s.searchChunksFTS(ctx, q, lsn, limit)
	if err != nil {
		return nil, err
	}
	all := append(nodeHits, chunkHits...)
	sortSearchHits(all)
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

func (s *Store) searchNodesFTS(ctx context.Context, q string, lsn uint64, limit int) ([]SearchHit, error) {
	sql := fmt.Sprintf(
		"SELECT id, title, instructions, ts_rank(to_tsvector('english', instructions), websearch_to_tsquery('english', $q)) AS score "+
			"FROM %s AS OF LSN %d "+
			"WHERE to_tsvector('english', instructions) @@ websearch_to_tsquery('english', $q) "+
			"ORDER BY score DESC LIMIT %d",
		CollectionNodes, lsn, limit,
	)
	res, err := s.db.QueryWithParams(ctx, sql, libravdb.QueryParams{"q": q})
	if err != nil {
		return nil, fmt.Errorf("search nodes: %w", err)
	}
	return hitsFromNodeResults(res), nil
}

func (s *Store) searchChunksFTS(ctx context.Context, q string, lsn uint64, limit int) ([]SearchHit, error) {
	sql := fmt.Sprintf(
		"SELECT id, resource_id, resource_name, sha256, section, start_line, end_line, content, "+
			"ts_rank(to_tsvector('english', content), websearch_to_tsquery('english', $q)) AS score "+
			"FROM %s AS OF LSN %d "+
			"WHERE to_tsvector('english', content) @@ websearch_to_tsquery('english', $q) "+
			"ORDER BY score DESC LIMIT %d",
		CollectionResourceChunks, lsn, limit,
	)
	res, err := s.db.QueryWithParams(ctx, sql, libravdb.QueryParams{"q": q})
	if err != nil {
		return nil, fmt.Errorf("search resource chunks: %w", err)
	}
	return hitsFromChunkResults(res), nil
}

func hitsFromNodeResults(res *libravdb.SearchResults) []SearchHit {
	if res == nil {
		return nil
	}
	out := make([]SearchHit, 0, len(res.Results))
	for _, r := range res.Results {
		id := metaStr(r.Metadata, "id")
		if id == "" {
			id = r.ID
		}
		out = append(out, SearchHit{
			Kind:    "node",
			ID:      id,
			Title:   metaStr(r.Metadata, "title"),
			Snippet: makeSnippet(metaStr(r.Metadata, "instructions"), 240),
			Score:   extractSearchScore(r),
		})
	}
	return out
}

func hitsFromChunkResults(res *libravdb.SearchResults) []SearchHit {
	if res == nil {
		return nil
	}
	out := make([]SearchHit, 0, len(res.Results))
	for _, r := range res.Results {
		id := metaStr(r.Metadata, "id")
		if id == "" {
			id = r.ID
		}
		out = append(out, SearchHit{
			Kind:         "resource",
			ID:           id,
			ResourceID:   metaStr(r.Metadata, "resource_id"),
			ResourceName: metaStr(r.Metadata, "resource_name"),
			SHA256:       metaStr(r.Metadata, "sha256"),
			Section:      metaStr(r.Metadata, "section"),
			StartLine:    metaInt(r.Metadata, "start_line"),
			EndLine:      metaInt(r.Metadata, "end_line"),
			Snippet:      makeSnippet(metaStr(r.Metadata, "content"), 240),
			Score:        extractSearchScore(r),
		})
	}
	return out
}

func extractSearchScore(r *libravdb.SearchResult) float64 {
	if r == nil {
		return 0
	}
	if s := metaFloat(r.Metadata, "score"); s > 0 {
		return s
	}
	if r.Score > 0 {
		return float64(r.Score)
	}
	return 0
}

func sortSearchHits(hits []SearchHit) {
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		if hits[i].Kind != hits[j].Kind {
			return hits[i].Kind < hits[j].Kind
		}
		return hits[i].ID < hits[j].ID
	})
}

func makeSnippet(s string, maxLen int) string {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) <= maxLen {
		return trimmed
	}
	cut := runeSafeCut(trimmed, 0, maxLen)
	return trimmed[:cut] + "..."
}

func metaStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func metaInt(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	if f, ok := numericFloat(m[key]); ok {
		return int(f)
	}
	return 0
}

func metaFloat(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	if f, ok := numericFloat(m[key]); ok {
		return f
	}
	return 0
}
