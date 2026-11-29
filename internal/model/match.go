package model

import (
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MatchCandidate is one published skill projected for zero-DB-open routing (§10).
type MatchCandidate struct {
	SkillID     string      `json:"skill_id"`
	Name        string      `json:"name"`
	DisplayName string      `json:"display_name"`
	Kind        string      `json:"kind"`
	Version     string      `json:"version"`
	Description string      `json:"description"`
	Triggers    TriggerSpec `json:"triggers"`
}

// MatchQuery specifies the routing inputs to MatchSkills.
type MatchQuery struct {
	Intent string
	File   string
	Kind   string
	Limit  int
}

// MatchHit is one ranked routing candidate returned by match (§10).
type MatchHit struct {
	ID          string      `json:"id"`
	SkillID     string      `json:"skill_id"`
	Name        string      `json:"name"`
	Kind        string      `json:"kind"`
	Description string      `json:"description"`
	Version     string      `json:"version"`
	Triggers    TriggerSpec `json:"triggers"`
	Score       float64     `json:"score"`
	Reason      string      `json:"reason"` // always | regex | glob | lexical
}

// MatchSkills implements the three-tier progressive routing handoff (§10)
// purely in-memory over registry candidates (zero skill DB opens).
func MatchSkills(candidates []MatchCandidate, q MatchQuery) []MatchHit {
	limit := q.Limit
	if limit <= 0 {
		limit = 10
	}
	pool := filterByKind(candidates, q.Kind)
	if len(pool) == 0 {
		return []MatchHit{}
	}
	tier1, suppressedKinds := evaluateTier1(pool, q.File)
	intent := strings.TrimSpace(q.Intent)
	if intent == "" {
		return finalizeTier1Only(tier1, limit)
	}
	return rankWithIntent(pool, tier1, suppressedKinds, intent, q.File != "", limit)
}

func filterByKind(candidates []MatchCandidate, kind string) []MatchCandidate {
	k := strings.TrimSpace(kind)
	if k == "" {
		return candidates
	}
	out := make([]MatchCandidate, 0, len(candidates))
	for _, c := range candidates {
		if c.Kind == k {
			out = append(out, c)
		}
	}
	return out
}

type tier1Hit struct {
	candidate MatchCandidate
	reason    string
	priority  int // 3=regex, 2=glob, 1=always
}

func evaluateTier1(pool []MatchCandidate, file string) ([]tier1Hit, map[string]bool) {
	var hits []tier1Hit
	exclusiveKinds := map[string]bool{}
	for _, c := range pool {
		reason, prio := matchDeterministicTrigger(c.Triggers, file)
		if reason == "" {
			continue
		}
		hits = append(hits, tier1Hit{candidate: c, reason: reason, priority: prio})
		if c.Triggers.Exclusive {
			exclusiveKinds[c.Kind] = true
		}
	}
	return suppressNonExclusive(hits, exclusiveKinds), exclusiveKinds
}

func matchDeterministicTrigger(t TriggerSpec, file string) (string, int) {
	if file != "" {
		if matchesAnyRegex(t.Regex, file) {
			return "regex", 3
		}
		if matchesAnyGlob(t.Glob, file) {
			return "glob", 2
		}
	}
	if t.Always {
		return "always", 1
	}
	return "", 0
}

func suppressNonExclusive(hits []tier1Hit, exclusiveKinds map[string]bool) []tier1Hit {
	if len(exclusiveKinds) == 0 {
		return hits
	}
	out := make([]tier1Hit, 0, len(hits))
	for _, h := range hits {
		if exclusiveKinds[h.candidate.Kind] && !h.candidate.Triggers.Exclusive {
			continue
		}
		out = append(out, h)
	}
	return out
}

func finalizeTier1Only(hits []tier1Hit, limit int) []MatchHit {
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].priority != hits[j].priority {
			return hits[i].priority > hits[j].priority
		}
		return hits[i].candidate.Name < hits[j].candidate.Name
	})
	out := make([]MatchHit, 0, minInt(len(hits), limit))
	for i := 0; i < len(hits) && i < limit; i++ {
		out = append(out, toMatchHit(hits[i].candidate, float64(hits[i].priority), hits[i].reason))
	}
	return out
}

func rankWithIntent(pool []MatchCandidate, tier1 []tier1Hit, suppressed map[string]bool, intent string, hasFile bool, limit int) []MatchHit {
	qTokens := tokenizeLexical(intent)
	// Small token vocabularies are cheaper to keep in slices than per-candidate maps.
	docs := make([][]string, len(pool))
	tok := &tokenizer{}
	for i, c := range pool {
		docs[i] = uniqueTokens(tok.candidateTokens(c))
	}
	idf := computeIDF(docs)
	tier1ByName := make(map[string]tier1Hit, len(tier1))
	for _, h := range tier1 {
		tier1ByName[h.candidate.Name] = h
	}
	fileHits, alwaysHits, lexicalHits := partitionIntentCandidates(pool, docs, tier1ByName, suppressed, qTokens, idf, hasFile)
	sortMatchHits(fileHits)
	sortMatchHits(alwaysHits)
	sortMatchHits(lexicalHits)
	return mergeBoundedHits(fileHits, alwaysHits, lexicalHits, limit)
}

func partitionIntentCandidates(
	pool []MatchCandidate,
	docs [][]string,
	tier1 map[string]tier1Hit,
	suppressed map[string]bool,
	qTokens []string,
	idf map[string]float64,
	hasFile bool,
) ([]MatchHit, []MatchHit, []MatchHit) {
	var fileHits, alwaysHits, lexicalHits []MatchHit
	for i, c := range pool {
		score := scoreCandidate(docs[i], qTokens, idf)
		if h, ok := tier1[c.Name]; ok {
			hit := toMatchHit(c, score+float64(h.priority), h.reason)
			if h.reason == "always" {
				alwaysHits = append(alwaysHits, hit)
			} else {
				fileHits = append(fileHits, hit)
			}
			continue
		}
		if (suppressed[c.Kind] && !c.Triggers.Exclusive) || score <= 0 {
			continue
		}
		lexicalHits = append(lexicalHits, toMatchHit(c, score, "lexical"))
	}
	return fileHits, alwaysHits, lexicalHits
}

func mergeBoundedHits(fileHits, alwaysHits, lexicalHits []MatchHit, limit int) []MatchHit {
	out := make([]MatchHit, 0, limit)
	for _, group := range [][]MatchHit{fileHits, alwaysHits, lexicalHits} {
		for _, h := range group {
			if len(out) >= limit {
				return out
			}
			out = append(out, h)
		}
	}
	return out
}

func sortMatchHits(hits []MatchHit) {
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Name < hits[j].Name
	})
}

func toMatchHit(c MatchCandidate, score float64, reason string) MatchHit {
	return MatchHit{
		ID:          c.Name,
		SkillID:     c.SkillID,
		Name:        c.Name,
		Kind:        c.Kind,
		Description: c.Description,
		Version:     c.Version,
		Triggers:    c.Triggers,
		Score:       math.Round(score*10000) / 10000,
		Reason:      reason,
	}
}

// --- Glob & Regex triggers ---

func matchesAnyRegex(patterns []string, target string) bool {
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err == nil && re.MatchString(target) {
			return true
		}
	}
	return false
}

func matchesAnyGlob(patterns []string, target string) bool {
	clean := filepath.ToSlash(filepath.Clean(target))
	for _, p := range patterns {
		if matchGlobPattern(filepath.ToSlash(p), clean) {
			return true
		}
	}
	return false
}

func matchGlobPattern(pattern string, target string) bool {
	if !strings.Contains(pattern, "**") {
		ok, err := filepath.Match(pattern, target)
		return err == nil && ok
	}
	reExpr := globToRegex(pattern)
	re, err := regexp.Compile(reExpr)
	return err == nil && re.MatchString(target)
}

func globToRegex(glob string) string {
	var sb strings.Builder
	sb.WriteString("^")
	for i := 0; i < len(glob); i++ {
		if i+1 < len(glob) && glob[i] == '*' && glob[i+1] == '*' {
			sb.WriteString(".*")
			i++
			if i+1 < len(glob) && glob[i+1] == '/' {
				i++
			}
			continue
		}
		writeGlobChar(&sb, glob[i])
	}
	sb.WriteString("$")
	return sb.String()
}

func writeGlobChar(sb *strings.Builder, c byte) {
	switch c {
	case '*':
		sb.WriteString("[^/]*")
	case '?':
		sb.WriteString("[^/]")
	default:
		sb.WriteString(regexp.QuoteMeta(string(c)))
	}
}

// --- Tier-2 Lexical Scorer (token overlap + English stemming + IDF) ---

func computeIDF(docs [][]string) map[string]float64 {
	df := map[string]int{}
	for _, doc := range docs {
		for _, tok := range doc {
			df[tok]++
		}
	}
	n := float64(len(docs))
	idf := make(map[string]float64, len(df))
	for tok, count := range df {
		idf[tok] = math.Log((n+1.0)/(float64(count)+1.0)) + 1.0
	}
	return idf
}

func scoreCandidate(doc, qTokens []string, idf map[string]float64) float64 {
	if len(qTokens) == 0 {
		return 0
	}
	var score float64
	for i, qt := range qTokens {
		if containsToken(qTokens[:i], qt) {
			continue
		}
		if !containsToken(doc, qt) {
			continue
		}
		w := idf[qt]
		if w == 0 {
			w = 1.0
		}
		score += w
	}
	return score
}

func uniqueTokens(tokens []string) []string {
	unique := tokens[:0]
	for _, token := range tokens {
		if containsToken(unique, token) {
			continue
		}
		unique = append(unique, token)
	}
	return unique
}

func containsToken(tokens []string, target string) bool {
	for _, token := range tokens {
		if token == target {
			return true
		}
	}
	return false
}

// tokenizer scans candidate text into lexical tokens. It keeps one scratch
// buffer for the token boundaries so that tokenizing a whole candidate pool
// allocates the boundary buffer only once.
type tokenizer struct {
	bounds []int32
}

// candidateTokens collects the searchable tokens of a candidate.
//
// The fields are lowercased into a single buffer and scanned for token
// boundaries instead of being joined and then tokenized. Joining allocated a
// buffer per candidate, the lowercase allocated a second copy, the split
// allocated a third slice and called a predicate closure once per rune, and
// the field slice was grown twice per candidate. Together they were about 90%
// of the allocations of tier-2 lexical ranking.
func (t *tokenizer) candidateTokens(c MatchCandidate) []string {
	text := t.lowerText(c)
	t.bounds = tokenBounds(text, t.bounds[:0])
	out := make([]string, 0, len(t.bounds)/2)
	for i := 0; i+1 < len(t.bounds); i += 2 {
		token := text[t.bounds[i]:t.bounds[i+1]]
		if len(token) < 2 {
			continue
		}
		out = append(out, stemEnglish(token))
	}
	return out
}

// lowerText returns the candidate's searchable text lowercased, with a space
// after every field so that adjacent fields never form one token.
func (t *tokenizer) lowerText(c MatchCandidate) string {
	var sb strings.Builder
	sb.Grow(candidateTextLenHint(c))
	writeLowerField(&sb, c.Name)
	writeLowerField(&sb, c.DisplayName)
	writeLowerField(&sb, c.Description)
	for _, pattern := range c.Triggers.Regex {
		writeLowerField(&sb, pattern)
	}
	for _, pattern := range c.Triggers.Glob {
		writeLowerField(&sb, pattern)
	}
	return sb.String()
}

// candidateTextLenHint returns a capacity hint for the lowercased text of a
// candidate. It is exact for ASCII text; longer case mappings and invalid
// UTF-8 bytes can expand, in which case the builder grows.
func candidateTextLenHint(c MatchCandidate) int {
	fields := 3 + len(c.Triggers.Regex) + len(c.Triggers.Glob)
	n := len(c.Name) + len(c.DisplayName) + len(c.Description)
	for _, pattern := range c.Triggers.Regex {
		n += len(pattern)
	}
	for _, pattern := range c.Triggers.Glob {
		n += len(pattern)
	}
	return n + fields
}

// writeLowerField writes the lowercased form of s to sb followed by a space.
func writeLowerField(sb *strings.Builder, s string) {
	writeLower(sb, s)
	sb.WriteByte(' ')
}

// writeLower writes the lowercased form of s to sb. It matches
// strings.ToLower byte for byte: ASCII bytes are folded in place and every
// other rune is mapped with unicode.ToLower.
func writeLower(sb *strings.Builder, s string) {
	for i := 0; i < len(s); {
		r := rune(s[i])
		if r < utf8.RuneSelf {
			if 'A' <= r && r <= 'Z' {
				r += 'a' - 'A'
			}
			sb.WriteByte(byte(r))
			i++
			continue
		}
		decoded, size := utf8.DecodeRuneInString(s[i:])
		sb.WriteRune(unicode.ToLower(decoded))
		i += size
	}
}

// tokenBounds appends the byte offsets of every maximal run of alphanumeric
// runes in text to bounds. It mirrors strings.FieldsFunc over the same
// separator rule.
func tokenBounds(text string, bounds []int32) []int32 {
	start := -1
	for i := 0; i < len(text); {
		r := rune(text[i])
		size := 1
		isToken := false
		if r < utf8.RuneSelf {
			isToken = isASCIITokenRune(byte(r))
		} else {
			r, size = utf8.DecodeRuneInString(text[i:])
			isToken = isTokenRuneWide(r)
		}
		if isToken {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			bounds = append(bounds, int32(start), int32(i))
			start = -1
		}
		i += size
	}
	if start >= 0 {
		bounds = append(bounds, int32(start), int32(len(text)))
	}
	return bounds
}

// isASCIITokenRune reports whether an ASCII byte belongs to a lexical token.
// The ASCII letters are A-Z and a-z and the ASCII digits are 0-9, which is
// what unicode.IsLetter and unicode.IsDigit report for ASCII.
func isASCIITokenRune(b byte) bool {
	return 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9'
}

// isTokenRuneWide classifies a rune outside ASCII. It is kept separate from
// the ASCII path so that the common case stays small enough to inline.
func isTokenRuneWide(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func tokenizeLexical(s string) []string {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if len(f) < 2 {
			continue
		}
		out = append(out, stemEnglish(f))
	}
	return out
}

func stemEnglish(word string) string {
	for _, suffix := range []string{"ations", "ation", "ments", "ment", "ings", "ing", "ies", "ied", "ers", "er", "ed", "es", "s"} {
		if len(word) > len(suffix)+2 && strings.HasSuffix(word, suffix) {
			if suffix == "ies" || suffix == "ied" {
				return word[:len(word)-3] + "y"
			}
			return word[:len(word)-len(suffix)]
		}
	}
	return word
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
