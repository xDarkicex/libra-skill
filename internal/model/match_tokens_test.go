package model

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"unicode"
)

// referenceCandidateTokens reproduces the token list produced before the
// single-pass rewrite: join the candidate's fields, lowercase the join, split
// it on non-alphanumeric runes and stem what survives. It is the oracle for
// the rewrite and must agree with tokenizeLexical, which is unchanged.
func referenceCandidateTokens(c MatchCandidate) []string {
	var parts []string
	parts = append(parts, c.Name, c.DisplayName, c.Description)
	parts = append(parts, c.Triggers.Regex...)
	parts = append(parts, c.Triggers.Glob...)
	return tokenizeLexical(strings.Join(parts, " "))
}

func referenceStemEnglish(word string) string {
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

func tokenCorpus() []MatchCandidate {
	return []MatchCandidate{
		{},
		{Name: "db-migration-auditor"},
		{Name: "DB-Migration-Auditor", DisplayName: "DB Migration Auditor"},
		{
			SkillID:     "s1",
			Name:        "db-migration-auditor",
			DisplayName: "DB Migration Auditor",
			Description: "Audit postgres SQL migrations for lock contention and unsafe DDL",
			Triggers: TriggerSpec{
				Glob:  []string{"migrations/**/*.sql", "*.sql"},
				Regex: []string{`(?i)alter\s+table`},
			},
		},
		{Name: "a", DisplayName: "b", Description: "c"},
		{Name: "one 1 two 22 three"},
		{Name: "!!! --- ...", Description: "@#$%^&*()"},
		{Name: "trailing-punctuation!!", Description: "??"},
		{Name: "Ünïcödé Ñame", Description: "Grüße aus München"},
		{Name: "turkish", Description: "İstanbul İİİ"},
		{Name: "german", Description: "Straße ẞ straßes"},
		{Name: "kelvin", Description: "K K"},
		{Name: "greek", Description: "ΣΟΦΟΣ σοφος"},
		{Name: "cjk", Description: "日本語 中文 한국어"},
		{Name: "arabic", Description: "مرحبا بالعالم"},
		{Name: "emoji", Description: "rocket 🚀 ship 🛳"},
		{Name: "invalid-utf8", Description: "bad\xffbyte"},
		{Name: "invalid-utf8-2", Description: "\xff\xfe trailing"},
		{Name: "mixed", Description: "CamelCase_snake-case kebab-case"},
		{Name: "digits", Description: "version 2 point 0 release 10"},
		{Name: "glob-only", Triggers: TriggerSpec{Glob: []string{"**/*_test.go"}}},
		{Name: "regex-only", Triggers: TriggerSpec{Regex: []string{`(?i)alter\s+table`}}},
		{
			Name: "many-triggers",
			Triggers: TriggerSpec{
				Glob:  []string{"a/*.go", "b/*.go", "c/*.go"},
				Regex: []string{`^x`, `^y`, `^z`},
			},
		},
		{Name: "stemming", Description: "migrations operations configurations deployments inquiries"},
	}
}

func TestCandidateTokensMatchesReference(t *testing.T) {
	tok := &tokenizer{}
	for i, c := range tokenCorpus() {
		got := tok.candidateTokens(c)
		want := referenceCandidateTokens(c)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("candidate %d (%+v): got tokens %q, want %q", i, c, got, want)
		}
	}
}

func TestStemEnglishMatchesReferenceRules(t *testing.T) {
	words := []string{"", "a", "ab", "abc", "configuration", "operations", "studies", "tried", "Straße", "bad\xffbyte"}
	for _, suffix := range []string{"ations", "ation", "ments", "ment", "ings", "ing", "ies", "ied", "ers", "er", "ed", "es", "s"} {
		words = append(words, "ab"+suffix, "pre"+suffix, "pre"+suffix+"x")
	}
	for _, word := range words {
		if got, want := stemEnglish(word), referenceStemEnglish(word); got != want {
			t.Errorf("stemEnglish(%q) = %q, want %q", word, got, want)
		}
	}
}

func TestCandidateTokensMatchesReferenceRandom(t *testing.T) {
	alphabet := []string{
		"a", "b", "z", "A", "Z", "0", "9", " ", "-", "_", ".", "/", "*", "!", "?",
		"ü", "ñ", "Σ", "σ", "İ", "ß", "日", "🚀", "\xff",
	}
	rng := rand.New(rand.NewSource(20261129))
	tok := &tokenizer{}
	for i := 0; i < 500; i++ {
		var sb strings.Builder
		for n := rng.Intn(24); n > 0; n-- {
			sb.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		c := MatchCandidate{
			Name:        sb.String(),
			DisplayName: sb.String(),
			Description: sb.String(),
			Triggers: TriggerSpec{
				Glob:  []string{sb.String()},
				Regex: []string{sb.String()},
			},
		}
		got := tok.candidateTokens(c)
		want := referenceCandidateTokens(c)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("case %d (%q): got tokens %q, want %q", i, c.Description, got, want)
		}
	}
}

func TestCandidateTokensReusesScratchAcrossCandidates(t *testing.T) {
	tok := &tokenizer{}
	first := tok.candidateTokens(MatchCandidate{Name: "alpha beta", Description: "gamma delta"})
	second := tok.candidateTokens(MatchCandidate{Name: "epsilon", Description: "zeta"})

	if want := referenceCandidateTokens(MatchCandidate{Name: "alpha beta", Description: "gamma delta"}); !reflect.DeepEqual(first, want) {
		t.Fatalf("first candidate: got %q, want %q", first, want)
	}
	if want := referenceCandidateTokens(MatchCandidate{Name: "epsilon", Description: "zeta"}); !reflect.DeepEqual(second, want) {
		t.Fatalf("second candidate: got %q, want %q", second, want)
	}
}

func TestAppendCandidateTokensPreservesDocumentsAcrossGrowth(t *testing.T) {
	candidates := tokenCorpus()
	tok := &tokenizer{}
	allTokens := make([]string, 0, 1)
	docs := make([][]string, len(candidates))
	for i, c := range candidates {
		start := len(allTokens)
		allTokens = tok.appendCandidateTokens(c, allTokens)
		docs[i] = uniqueTokens(allTokens[start:])
		allTokens = allTokens[:start+len(docs[i])]
	}

	for i, c := range candidates {
		want := uniqueTokens(referenceCandidateTokens(c))
		if !reflect.DeepEqual(docs[i], want) {
			t.Fatalf("candidate %d: got tokens %q, want %q", i, docs[i], want)
		}
	}
}

func TestCandidateTokensDoesNotMutateCandidate(t *testing.T) {
	c := MatchCandidate{Name: "name", Description: "description", Triggers: TriggerSpec{Glob: []string{"*.go"}}}
	before := c
	tok := &tokenizer{}
	tok.candidateTokens(c)
	if !reflect.DeepEqual(c, before) {
		t.Fatalf("candidate mutated: got %+v, want %+v", c, before)
	}
}

func TestWriteLowerMatchesStringsToLower(t *testing.T) {
	inputs := []string{
		"", "a", "A", "ABC", "abcABC123", "Ünïcödé", "İstanbul", "Straße",
		"K", "ΣΟΦΟΣ", "日本語", "bad\xffbyte", "MiXeD CaSe 123 !@#",
	}
	var sb strings.Builder
	for _, in := range inputs {
		sb.Reset()
		writeLower(&sb, in)
		if got, want := sb.String(), strings.ToLower(in); got != want {
			t.Fatalf("writeLower(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsASCIITokenRuneMatchesUnicode(t *testing.T) {
	for b := 0; b < 128; b++ {
		r := rune(b)
		want := unicode.IsLetter(r) || unicode.IsDigit(r)
		if got := isASCIITokenRune(byte(b)); got != want {
			t.Fatalf("isASCIITokenRune(%d) = %v, want %v", b, got, want)
		}
	}
}

func TestIsTokenRuneWideMatchesUnicode(t *testing.T) {
	runes := []rune{0, ' ', 'a', 'Z', '0', '9', '_', '.', 0x7f, 0x80, 0xff,
		'ü', 'ñ', 'Σ', 'σ', 'ς', 'İ', 'ß', 'ẞ', '日', '本', '🚀', '١', '²', '½'}
	for _, r := range runes {
		want := unicode.IsLetter(r) || unicode.IsDigit(r)
		if got := isTokenRuneWide(r); got != want {
			t.Fatalf("isTokenRuneWide(%q) = %v, want %v", r, got, want)
		}
	}
}

func TestTokenBoundsMatchesFieldsFunc(t *testing.T) {
	inputs := []string{
		"", "a", "ab cd", "one  two   three", "Ünïcödé Ñame",
		"bad\xffbyte", "日本語 text", "trailing ", " leading", "123 456",
	}
	for _, in := range inputs {
		fields := strings.FieldsFunc(in, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		bounds := tokenBounds(in, nil)
		if len(bounds)/2 != len(fields) {
			t.Fatalf("tokenBounds(%q): got %d runs, want %d", in, len(bounds)/2, len(fields))
		}
		for i, f := range fields {
			got := in[bounds[2*i]:bounds[2*i+1]]
			if got != f {
				t.Fatalf("tokenBounds(%q) run %d: got %q, want %q", in, i, got, f)
			}
		}
	}
}

func TestCandidateTextLenHintCoversLowerText(t *testing.T) {
	tok := &tokenizer{}
	for i, c := range tokenCorpus() {
		text := tok.lowerText(c)
		// A source byte can expand to at most three bytes: an invalid byte
		// becomes the three-byte replacement character.
		if len(text) > 3*candidateTextLenHint(c) {
			t.Fatalf("candidate %d: lowercased text is %d bytes, hint is %d", i, len(text), candidateTextLenHint(c))
		}
	}
}

func TestCandidateTextLenHintIsExactForASCII(t *testing.T) {
	tok := &tokenizer{}
	ascii := MatchCandidate{
		Name:        "db-migration-auditor",
		DisplayName: "DB Migration Auditor",
		Description: "Audit postgres SQL migrations for lock contention and unsafe DDL",
		Triggers: TriggerSpec{
			Glob:  []string{"migrations/**/*.sql"},
			Regex: []string{`(?i)alter\s+table`},
		},
	}
	text := tok.lowerText(ascii)
	if len(text) != candidateTextLenHint(ascii) {
		t.Fatalf("lowercased text is %d bytes, hint is %d; want equal so the builder never grows", len(text), candidateTextLenHint(ascii))
	}
}
