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
	textCapacity := 0
	maxBoundaryEntries := 0
	for _, c := range pool {
		hint := candidateTextLenHint(c)
		textCapacity += hint
		if hint > maxBoundaryEntries {
			maxBoundaryEntries = hint
		}
	}
	allTokens := make([]string, 0, len(pool)*12)
	tok := &tokenizer{bounds: make([]int32, 0, maxBoundaryEntries)}
	tok.text.Grow(textCapacity)
	for i, c := range pool {
		start := len(allTokens)
		allTokens = tok.appendCandidateTokens(c, allTokens)
		docs[i] = uniqueTokens(allTokens[start:])
		allTokens = allTokens[:start+len(docs[i])]
	}
	idf := computeIDF(docs, qTokens)
	tier1ByName := make(map[string]tier1Hit, len(tier1))
	for _, h := range tier1 {
		tier1ByName[h.candidate.Name] = h
	}
	hits := partitionIntentCandidates(pool, docs, tier1ByName, suppressed, qTokens, idf, hasFile)
	sortMatchHits(hits)
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func partitionIntentCandidates(
	pool []MatchCandidate,
	docs [][]string,
	tier1 map[string]tier1Hit,
	suppressed map[string]bool,
	qTokens []string,
	idf map[string]float64,
	hasFile bool,
) []MatchHit {
	hits := make([]MatchHit, 0, len(pool))
	for i, c := range pool {
		score := scoreCandidate(docs[i], qTokens, idf)
		if h, ok := tier1[c.Name]; ok {
			hits = append(hits, toMatchHit(c, score+float64(h.priority), h.reason))
			continue
		}
		if (suppressed[c.Kind] && !c.Triggers.Exclusive) || score <= 0 {
			continue
		}
		hits = append(hits, toMatchHit(c, score, "lexical"))
	}
	return hits
}

func sortMatchHits(hits []MatchHit) {
	sort.Slice(hits, func(i, j int) bool {
		groupI, groupJ := matchHitGroup(hits[i].Reason), matchHitGroup(hits[j].Reason)
		if groupI != groupJ {
			return groupI < groupJ
		}
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Name < hits[j].Name
	})
}

func matchHitGroup(reason string) int {
	switch reason {
	case "regex", "glob":
		return 0
	case "always":
		return 1
	default:
		return 2
	}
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

func computeIDF(docs [][]string, queryTokens []string) map[string]float64 {
	idf := make(map[string]float64, len(queryTokens))
	for _, tok := range queryTokens {
		idf[tok] = 0
	}
	for _, doc := range docs {
		for _, tok := range doc {
			if _, ok := idf[tok]; ok {
				idf[tok]++
			}
		}
	}
	n := float64(len(docs))
	for tok, count := range idf {
		if count > 0 {
			idf[tok] = math.Log((n+1.0)/(count+1.0)) + 1.0
		}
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

// tokenizer scans candidate text into lexical tokens. It reuses one boundary
// buffer and one growing text buffer across the candidate pool.
type tokenizer struct {
	bounds []int32
	text   strings.Builder
}

// candidateTokens collects the searchable tokens of a candidate.
func (t *tokenizer) candidateTokens(c MatchCandidate) []string {
	tokens := t.appendCandidateTokens(c, nil)
	if tokens == nil {
		return []string{}
	}
	return tokens
}

// appendCandidateTokens appends tokens to dst while retaining their source
// text in the tokenizer buffer.
func (t *tokenizer) appendCandidateTokens(c MatchCandidate, dst []string) []string {
	start := t.text.Len()
	writeCandidateLowerText(&t.text, c)
	text := t.text.String()[start:]
	t.bounds = tokenBounds(text, t.bounds[:0])
	for i := 0; i+1 < len(t.bounds); i += 2 {
		token := text[t.bounds[i]:t.bounds[i+1]]
		if len(token) < 2 {
			continue
		}
		dst = append(dst, stemEnglish(token))
	}
	return dst
}

// lowerText returns the candidate's searchable text lowercased, with a space
// after every field so that adjacent fields never form one token.
func (t *tokenizer) lowerText(c MatchCandidate) string {
	var sb strings.Builder
	sb.Grow(candidateTextLenHint(c))
	writeCandidateLowerText(&sb, c)
	return sb.String()
}

func writeCandidateLowerText(sb *strings.Builder, c MatchCandidate) {
	writeLowerField(sb, c.Name)
	writeLowerField(sb, c.DisplayName)
	writeLowerField(sb, c.Description)
	for _, pattern := range c.Triggers.Regex {
		writeLowerField(sb, pattern)
	}
	for _, pattern := range c.Triggers.Glob {
		writeLowerField(sb, pattern)
	}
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
	if len(word) < 4 {
		return word
	}
	switch word[len(word)-1] {
	case 's':
		return stemPlural(word)
	case 'n':
		return removeEnglishSuffix(word, "ation")
	case 't':
		return removeEnglishSuffix(word, "ment")
	case 'g':
		return removeEnglishSuffix(word, "ing")
	case 'd':
		return stemPast(word)
	case 'r':
		return removeEnglishSuffix(word, "er")
	default:
		return word
	}
}

func stemPlural(word string) string {
	if englishSuffixMatches(word, "ations") {
		return word[:len(word)-6]
	}
	if englishSuffixMatches(word, "ments") {
		return word[:len(word)-5]
	}
	if englishSuffixMatches(word, "ings") {
		return word[:len(word)-4]
	}
	if englishSuffixMatches(word, "ies") {
		return word[:len(word)-3] + "y"
	}
	if englishSuffixMatches(word, "ers") {
		return word[:len(word)-3]
	}
	if englishSuffixMatches(word, "es") {
		return word[:len(word)-2]
	}
	if englishSuffixMatches(word, "s") {
		return word[:len(word)-1]
	}
	return word
}

func stemPast(word string) string {
	if englishSuffixMatches(word, "ied") {
		return word[:len(word)-3] + "y"
	}
	if englishSuffixMatches(word, "ed") {
		return word[:len(word)-2]
	}
	return word
}

func removeEnglishSuffix(word, suffix string) string {
	if !englishSuffixMatches(word, suffix) {
		return word
	}
	return word[:len(word)-len(suffix)]
}

func englishSuffixMatches(word, suffix string) bool {
	return len(word) > len(suffix)+2 && strings.HasSuffix(word, suffix)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
