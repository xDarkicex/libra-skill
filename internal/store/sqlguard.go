package store

import (
	"errors"
	"fmt"
	"strings"

	"github.com/xDarkicex/lexer"
)

// Sentinel errors returned by the §8 read-only SQL guard.
var (
	ErrSQLRefused         = errors.New("SQL query refused by read-only guard")
	ErrCollectionNotFound = errors.New("collection not found")
)

var systemCollections = map[string]bool{
	CollectionSkill:          true,
	CollectionEdges:          true,
	CollectionResources:      true,
	CollectionResourceChunks: true,
	CollectionDependencies:   true,
	CollectionPublications:   true,
	CollectionTags:           true,
}

var forbiddenSQLKeywords = map[string]bool{
	"INSERT": true, "UPDATE": true, "DELETE": true, "UPSERT": true,
	"CREATE": true, "DROP": true, "ALTER": true, "TRUNCATE": true,
	"ATTACH": true, "DETACH": true, "PRAGMA": true, "COPY": true,
	"INTO": true, "VACUUM": true, "BEGIN": true, "COMMIT": true,
	"ROLLBACK": true, "MERGE": true, "SET": true, "REMOVE": true,
	"GRANT": true, "REVOKE": true, "EXPLAIN": true,
}

var allowedSQLFunctions = map[string]bool{
	"COUNT": true, "SUM": true, "AVG": true, "MIN": true, "MAX": true,
	"LOWER": true, "UPPER": true, "LENGTH": true, "COALESCE": true,
	"NULLIF": true, "SUBSTR": true, "TRIM": true, "JSON_EXTRACT": true,
	"TO_TSVECTOR": true, "PLAINTO_TSQUERY": true, "WEBSEARCH_TO_TSQUERY": true,
	"PHRASETO_TSQUERY": true, "TS_RANK": true, "FTS_RANK": true,
}

var nonFunctionKeywords = map[string]bool{
	"IN": true, "EXISTS": true, "VALUES": true, "CAST": true, "CASE": true,
	"OVER": true, "PARTITION": true, "AS": true, "AND": true, "OR": true,
	"NOT": true, "WHEN": true, "THEN": true, "ELSE": true, "FROM": true,
	"WHERE": true, "ON": true, "USING": true, "GROUP": true, "ORDER": true,
	"HAVING": true, "LIMIT": true, "SELECT": true, "WITH": true, "UNION": true,
	"INTERSECT": true, "EXCEPT": true, "DISTINCT": true, "ALL": true, "MATCH": true,
}

type sqlTokKind int

const (
	tokWord sqlTokKind = iota
	tokString
	tokSymbol
)

type sqlToken struct {
	kind  sqlTokKind
	raw   string
	upper string
	start int
	end   int
}

// ValidateAndRewriteSQL enforces the §8 read-only SQL boundary:
//   - single SELECT (or non-mutating WITH ... SELECT); no semicolons or comments
//   - rejects all DDL/DML/Cypher-write keywords and caller-supplied AS OF
//   - allowlists only declared user collections (rejects internal collections)
//   - allowlists only safe scalar/aggregate/JSON/FTS functions
//   - rewrites every user collection table reference to `user_<name> AS OF LSN <lsn>`
func ValidateAndRewriteSQL(rawSQL string, allowedCollections map[string]bool, lsn uint64) (string, error) {
	tokens, err := tokenizeSQL(rawSQL)
	if err != nil {
		return "", err
	}
	if len(tokens) == 0 {
		return "", fmt.Errorf("%w: empty SQL query", ErrSQLRefused)
	}
	if err := checkSQLRootAndKeywords(tokens); err != nil {
		return "", err
	}
	if err := checkSQLFunctions(tokens); err != nil {
		return "", err
	}
	cteNames := collectCTENames(tokens)
	return rewriteTableReferences(rawSQL, tokens, allowedCollections, cteNames, lsn)
}

// tokenizeSQL delegates SQL lexing directly to github.com/xDarkicex/lexer
// (the same lexer libraVDB uses) rather than maintaining a custom scanner.
func tokenizeSQL(s string) ([]sqlToken, error) {
	scanner := lexer.New([]byte(s))
	var tokens []sqlToken
	for {
		tok, ok := scanner.Next()
		if !ok || tok.Kind == lexer.KindEOF {
			return tokens, nil
		}
		raw := s[tok.Start:tok.End]
		if err := checkLexedToken(tok.Kind, raw); err != nil {
			return nil, err
		}
		if tok.Kind == lexer.KindWhitespace {
			continue
		}
		tokens = append(tokens, classifyLexedToken(tok, raw))
	}
}

func checkLexedToken(kind lexer.Kind, raw string) error {
	if kind == lexer.KindError {
		return fmt.Errorf("%w: invalid SQL token %q", ErrSQLRefused, raw)
	}
	if kind == lexer.KindWhitespace && (strings.HasPrefix(raw, "--") || strings.HasPrefix(raw, "/*")) {
		return fmt.Errorf("%w: SQL comments are not permitted", ErrSQLRefused)
	}
	if raw == ";" {
		return fmt.Errorf("%w: multiple statements or semicolons are not permitted", ErrSQLRefused)
	}
	return nil
}

func classifyLexedToken(tok lexer.Token, raw string) sqlToken {
	if tok.Kind == lexer.KindString {
		return sqlToken{kind: tokString, raw: raw, start: int(tok.Start), end: int(tok.End)}
	}
	if tok.Kind == lexer.KindIdentifier || tok.Kind >= lexer.KindSelect {
		unquoted := strings.Trim(raw, `"`)
		return sqlToken{
			kind:  tokWord,
			raw:   raw,
			upper: strings.ToUpper(unquoted),
			start: int(tok.Start),
			end:   int(tok.End),
		}
	}
	return sqlToken{kind: tokSymbol, raw: raw, start: int(tok.Start), end: int(tok.End)}
}

func checkSQLRootAndKeywords(tokens []sqlToken) error {
	first := tokens[0]
	if first.kind != tokWord || (first.upper != "SELECT" && first.upper != "WITH") {
		return fmt.Errorf("%w: only SELECT queries are permitted", ErrSQLRefused)
	}
	hasSelect, err := scanForbiddenTokens(tokens)
	if err != nil {
		return err
	}
	if !hasSelect {
		return fmt.Errorf("%w: query must contain a SELECT statement", ErrSQLRefused)
	}
	return nil
}

func scanForbiddenTokens(tokens []sqlToken) (bool, error) {
	hasSelect := false
	for i, tok := range tokens {
		if tok.kind != tokWord {
			continue
		}
		if tok.upper == "SELECT" {
			hasSelect = true
		}
		if forbiddenSQLKeywords[tok.upper] {
			return false, fmt.Errorf("%w: keyword %s is forbidden", ErrSQLRefused, tok.upper)
		}
		if isAsOfPair(tokens, i) {
			return false, fmt.Errorf("%w: caller-supplied AS OF is forbidden; use --session or --as-of", ErrSQLRefused)
		}
	}
	return hasSelect, nil
}

func isAsOfPair(tokens []sqlToken, i int) bool {
	return tokens[i].upper == "AS" && i+1 < len(tokens) && tokens[i+1].kind == tokWord && tokens[i+1].upper == "OF"
}

func checkSQLFunctions(tokens []sqlToken) error {
	for i := 0; i+1 < len(tokens); i++ {
		if !isFunctionCallSite(tokens, i) {
			continue
		}
		tok := tokens[i]
		if nonFunctionKeywords[tok.upper] || allowedSQLFunctions[tok.upper] {
			continue
		}
		return fmt.Errorf("%w: function %q is not in the read-only allowlist", ErrSQLRefused, tok.raw)
	}
	return nil
}

func isFunctionCallSite(tokens []sqlToken, i int) bool {
	if tokens[i].kind != tokWord || tokens[i+1].kind != tokSymbol || tokens[i+1].raw != "(" {
		return false
	}
	return !(i > 0 && tokens[i-1].kind == tokWord && tokens[i-1].upper == "AS")
}

func collectCTENames(tokens []sqlToken) map[string]bool {
	ctes := map[string]bool{}
	if len(tokens) == 0 || tokens[0].upper != "WITH" {
		return ctes
	}
	for i := 1; i+2 < len(tokens); i++ {
		if tokens[i].kind == tokWord && tokens[i+1].kind == tokWord && tokens[i+1].upper == "AS" &&
			tokens[i+2].kind == tokSymbol && tokens[i+2].raw == "(" {
			ctes[strings.ToLower(strings.Trim(tokens[i].raw, `"`))] = true
		}
	}
	return ctes
}

type tableRewrite struct {
	start       int
	end         int
	replacement string
}

func rewriteTableReferences(rawSQL string, tokens []sqlToken, allowed map[string]bool, ctes map[string]bool, lsn uint64) (string, error) {
	var rewrites []tableRewrite
	inFromDepth := -1
	depth := 0
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		depth = updateParenDepth(depth, tok)
		if inFromDepth == depth && isFromClauseTerminator(tok) {
			inFromDepth = -1
		}
		if !expectsTableAfter(tok, depth, inFromDepth) {
			continue
		}
		if tok.upper == "FROM" {
			inFromDepth = depth
		}
		if i+1 >= len(tokens) {
			break
		}
		rw, ok, err := checkNextTableToken(tokens, i, allowed, ctes, lsn)
		if err != nil {
			return "", err
		}
		if ok {
			rewrites = append(rewrites, rw)
		}
	}
	return applyRewrites(rawSQL, rewrites), nil
}

func updateParenDepth(depth int, tok sqlToken) int {
	if tok.kind != tokSymbol {
		return depth
	}
	if tok.raw == "(" {
		return depth + 1
	}
	if tok.raw == ")" && depth > 0 {
		return depth - 1
	}
	return depth
}

func expectsTableAfter(tok sqlToken, depth int, inFromDepth int) bool {
	if isTableIntroducer(tok) {
		return true
	}
	return inFromDepth >= 0 && depth == inFromDepth && tok.kind == tokSymbol && tok.raw == ","
}

func isFromClauseTerminator(tok sqlToken) bool {
	if tok.kind != tokWord {
		return false
	}
	switch tok.upper {
	case "WHERE", "GROUP", "ORDER", "HAVING", "LIMIT", "UNION", "INTERSECT", "EXCEPT", "ON", "USING":
		return true
	}
	return false
}

func checkNextTableToken(tokens []sqlToken, introIdx int, allowed map[string]bool, ctes map[string]bool, lsn uint64) (tableRewrite, bool, error) {
	prev := tokens[introIdx]
	next := tokens[introIdx+1]
	if next.kind == tokSymbol && next.raw == "(" {
		return tableRewrite{}, false, nil
	}
	if prev.upper == "JOIN" && next.kind == tokWord && next.upper == "MATCH" {
		return tableRewrite{}, false, nil
	}
	if next.kind != tokWord {
		return tableRewrite{}, false, fmt.Errorf("%w: invalid table reference %q", ErrSQLRefused, next.raw)
	}
	return resolveTableRewrite(tokens, introIdx+1, allowed, ctes, lsn)
}

func isTableIntroducer(tok sqlToken) bool {
	return tok.kind == tokWord && (tok.upper == "FROM" || tok.upper == "JOIN")
}

func resolveTableRewrite(tokens []sqlToken, idx int, allowed map[string]bool, ctes map[string]bool, lsn uint64) (tableRewrite, bool, error) {
	tok := tokens[idx]
	name := strings.ToLower(strings.Trim(tok.raw, `"`))
	if ctes[name] {
		return tableRewrite{}, false, nil
	}
	target, err := resolveAllowedCollection(name, allowed)
	if err != nil {
		return tableRewrite{}, false, err
	}
	alias, end := consumeTableAlias(tokens, idx)
	if alias != "" {
		return tableRewrite{start: tok.start, end: end, replacement: fmt.Sprintf("%s %s AS OF LSN %d", target, alias, lsn)}, true, nil
	}
	return tableRewrite{start: tok.start, end: tok.end, replacement: fmt.Sprintf("%s AS OF LSN %d", target, lsn)}, true, nil
}

func resolveAllowedCollection(name string, allowed map[string]bool) (string, error) {
	if name == CollectionNodes {
		return CollectionNodes, nil
	}
	if systemCollections[name] {
		return "", fmt.Errorf("%w: internal collection %q cannot be queried via --sql", ErrSQLRefused, name)
	}
	logical := strings.TrimPrefix(name, UserCollectionPrefix)
	internal := UserCollectionName(logical)
	if !allowed[internal] {
		return "", fmt.Errorf("%w: %q", ErrCollectionNotFound, name)
	}
	return internal, nil
}

func consumeTableAlias(tokens []sqlToken, tableIdx int) (string, int) {
	if tableIdx+1 >= len(tokens) {
		return "", tokens[tableIdx].end
	}
	next := tokens[tableIdx+1]
	if next.kind != tokWord || isAliasStopWord(next.upper) {
		return "", tokens[tableIdx].end
	}
	if next.upper == "AS" && tableIdx+2 < len(tokens) && tokens[tableIdx+2].kind == tokWord {
		return "AS " + tokens[tableIdx+2].raw, tokens[tableIdx+2].end
	}
	return next.raw, next.end
}

func isAliasStopWord(upper string) bool {
	switch upper {
	case "WHERE", "JOIN", "INNER", "LEFT", "RIGHT", "FULL", "CROSS", "ON", "USING",
		"GROUP", "ORDER", "HAVING", "LIMIT", "OFFSET", "UNION", "INTERSECT", "EXCEPT", "FROM":
		return true
	}
	return false
}

func applyRewrites(src string, rewrites []tableRewrite) string {
	if len(rewrites) == 0 {
		return src
	}
	var sb strings.Builder
	cursor := 0
	for _, rw := range rewrites {
		sb.WriteString(src[cursor:rw.start])
		sb.WriteString(rw.replacement)
		cursor = rw.end
	}
	sb.WriteString(src[cursor:])
	return sb.String()
}
