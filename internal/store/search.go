package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/xDarkicex/libravdb/libravdb"
)

const (
	maxFallbackTerms      = 12
	maxCollectionScanRows = 500
)

var searchStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true,
	"that": true, "this": true, "into": true, "about": true, "how": true,
	"what": true, "when": true, "where": true, "are": true, "not": true,
	"but": true, "use": true, "using": true, "all": true, "any": true,
	"can": true, "our": true, "your": true, "its": true, "or": true,
}

// SearchHit is one ranked lexical match from nodes, versioned resource_chunks,
// or user collections (§6, §8, §10).
type SearchHit struct {
	Kind         string         `json:"kind"` // "node" | "resource" | "collection"
	ID           string         `json:"id"`
	Title        string         `json:"title,omitempty"`
	Collection   string         `json:"collection,omitempty"`
	ResourceID   string         `json:"resource_id,omitempty"`
	ResourceName string         `json:"resource_name,omitempty"`
	SHA256       string         `json:"sha256,omitempty"`
	Section      string         `json:"section,omitempty"`
	StartLine    int            `json:"start_line,omitempty"`
	EndLine      int            `json:"end_line,omitempty"`
	Snippet      string         `json:"snippet"`
	Content      string         `json:"content,omitempty"`
	Record       map[string]any `json:"record,omitempty"`
	Score        float64        `json:"score"`
}

// UserCollectionNames returns the sorted logical names of user-defined
// collections stored in the skill database.
func (s *Store) UserCollectionNames(ctx context.Context) ([]string, error) {
	allowed, err := s.allowedUserCollections(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(allowed))
	for internal := range allowed {
		names = append(names, strings.TrimPrefix(internal, UserCollectionPrefix))
	}
	sort.Strings(names)
	return names, nil
}

// Search executes two-stage lexical search over nodes (instructions + title),
// versioned resource_chunks, and user collections at lsn (§6, §8, §10).
//
// Pass 1 runs strict websearch_to_tsquery (AND semantics for multi-word queries,
// preserving phrases and explicit OR). If Pass 1 finds zero hits, Pass 2
// sanitizes punctuation/code tokens and retries with a ranked OR fallback.
func (s *Store) Search(ctx context.Context, query string, lsn uint64, limit int) ([]SearchHit, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchHit{}, nil
	}
	if limit <= 0 {
		limit = 20
	}
	terms := extractFallbackTerms(q)
	hits, err := s.searchPass(ctx, q, terms, true, lsn, limit)
	if err != nil {
		return nil, err
	}
	if len(hits) > 0 || len(terms) == 0 {
		return hits, nil
	}
	orQuery := strings.Join(terms, " OR ")
	return s.searchPass(ctx, orQuery, terms, false, lsn, limit)
}

func (s *Store) searchPass(ctx context.Context, ftsQuery string, terms []string, requireAll bool, lsn uint64, limit int) ([]SearchHit, error) {
	nodeHits, err := s.searchNodesFTS(ctx, ftsQuery, lsn, limit)
	if err != nil {
		return nil, err
	}
	titleHits, err := s.searchNodeTitles(ctx, terms, requireAll, lsn, limit)
	if err != nil {
		return nil, err
	}
	chunkHits, err := s.searchChunksFTS(ctx, ftsQuery, lsn, limit)
	if err != nil {
		return nil, err
	}
	colHits, err := s.searchCollections(ctx, terms, requireAll, lsn, limit)
	if err != nil {
		return nil, err
	}
	merged := mergeSearchHits(nodeHits, titleHits, chunkHits, colHits)
	sortSearchHits(merged)
	if len(merged) > limit {
		merged = merged[:limit]
	}
	return merged, nil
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

func (s *Store) searchNodeTitles(ctx context.Context, terms []string, requireAll bool, lsn uint64, limit int) ([]SearchHit, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	col, err := s.db.GetCollection(CollectionNodes)
	if err != nil {
		return nil, nil
	}
	hits := make([]SearchHit, 0)
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		if ctx.Err() != nil || len(hits) >= limit {
			return false
		}
		title := metaStr(rec.Metadata, "title")
		score := matchTextTerms(title, terms, requireAll)
		if score <= 0 {
			return true
		}
		instr := metaStr(rec.Metadata, "instructions")
		hits = append(hits, SearchHit{
			Kind:    "node",
			ID:      recordIDOrMeta(rec),
			Title:   title,
			Snippet: makeSnippet(instr, 240),
			Content: strings.TrimSpace(instr),
			Score:   score,
		})
		return true
	})
	if err != nil {
		return nil, err
	}
	return hits, ctx.Err()
}

func (s *Store) searchCollections(ctx context.Context, terms []string, requireAll bool, lsn uint64, limit int) ([]SearchHit, error) {
	if len(terms) == 0 {
		return nil, nil
	}
	names, err := s.UserCollectionNames(ctx)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	hits := make([]SearchHit, 0)
	for _, name := range names {
		colHits, err := s.searchSingleCollection(ctx, name, terms, requireAll, lsn, limit)
		if err != nil {
			return nil, err
		}
		hits = append(hits, colHits...)
	}
	return hits, nil
}

func (s *Store) searchSingleCollection(ctx context.Context, colName string, terms []string, requireAll bool, lsn uint64, limit int) ([]SearchHit, error) {
	col, err := s.db.GetCollection(UserCollectionName(colName))
	if err != nil {
		return nil, nil
	}
	hits := make([]SearchHit, 0)
	scanned := 0
	err = col.ListVisibleAtLSN(ctx, lsn, func(rec *libravdb.Record) bool {
		if ctx.Err() != nil || scanned >= maxCollectionScanRows {
			return false
		}
		scanned++
		text := recordSearchText(rec.Metadata)
		score := matchTextTerms(text, terms, requireAll)
		if score <= 0 {
			return true
		}
		row := copyRecordMetadata(rec)
		hits = append(hits, SearchHit{
			Kind:       "collection",
			ID:         recordIDOrMeta(rec),
			Collection: colName,
			Snippet:    makeSnippet(text, 240),
			Record:     row,
			Score:      score,
		})
		return true
	})
	if err != nil {
		return nil, err
	}
	sortSearchHits(hits)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, ctx.Err()
}

func extractFallbackTerms(q string) []string {
	raw := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		if len(tok) < 2 || searchStopwords[tok] || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
		if len(out) >= maxFallbackTerms {
			break
		}
	}
	return out
}

func matchTextTerms(text string, terms []string, requireAll bool) float64 {
	if len(terms) == 0 || strings.TrimSpace(text) == "" {
		return 0
	}
	lower := strings.ToLower(text)
	matched := 0
	for _, term := range terms {
		if strings.Contains(lower, term) {
			matched++
		}
	}
	if requireAll && matched < len(terms) {
		return 0
	}
	if matched == 0 {
		return 0
	}
	return float64(matched) / float64(len(terms))
}

func recordSearchText(m map[string]any) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

func recordIDOrMeta(rec *libravdb.Record) string {
	if id := metaStr(rec.Metadata, "id"); id != "" {
		return id
	}
	return rec.ID
}

func copyRecordMetadata(rec *libravdb.Record) map[string]any {
	row := make(map[string]any, len(rec.Metadata)+1)
	for k, v := range rec.Metadata {
		row[k] = v
	}
	if _, ok := row["id"]; !ok && rec.ID != "" {
		row["id"] = rec.ID
	}
	return row
}

func mergeSearchHits(groups ...[]SearchHit) []SearchHit {
	byKey := make(map[string]SearchHit)
	for _, g := range groups {
		for _, h := range g {
			key := h.Kind + "\x00" + h.Collection + "\x00" + h.ID
			prev, exists := byKey[key]
			if !exists || h.Score > prev.Score {
				byKey[key] = h
			}
		}
	}
	out := make([]SearchHit, 0, len(byKey))
	for _, h := range byKey {
		out = append(out, h)
	}
	return out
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
		instr := metaStr(r.Metadata, "instructions")
		out = append(out, SearchHit{
			Kind:    "node",
			ID:      id,
			Title:   metaStr(r.Metadata, "title"),
			Snippet: makeSnippet(instr, 240),
			Content: strings.TrimSpace(instr),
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
		content := metaStr(r.Metadata, "content")
		out = append(out, SearchHit{
			Kind:         "resource",
			ID:           id,
			ResourceID:   metaStr(r.Metadata, "resource_id"),
			ResourceName: metaStr(r.Metadata, "resource_name"),
			SHA256:       metaStr(r.Metadata, "sha256"),
			Section:      metaStr(r.Metadata, "section"),
			StartLine:    metaInt(r.Metadata, "start_line"),
			EndLine:      metaInt(r.Metadata, "end_line"),
			Snippet:      makeSnippet(content, 240),
			Content:      strings.TrimSpace(content),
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
		if hits[i].Collection != hits[j].Collection {
			return hits[i].Collection < hits[j].Collection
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
