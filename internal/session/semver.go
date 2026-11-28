package session

import (
	"fmt"
	"strconv"
	"strings"
)

type semver struct {
	major int
	minor int
	patch int
}

// MatchConstraint checks whether version satisfies a SemVer constraint
// (empty, "*", exact "1.2.3", comparators ">=1.0.0 <2.0.0", "^1.2.3", "~1.2.3").
func MatchConstraint(version string, constraint string) (bool, error) {
	c := strings.TrimSpace(constraint)
	if c == "" || c == "*" {
		return true, nil
	}
	v, err := parseSemver(version)
	if err != nil {
		return false, err
	}
	clauses := splitConstraintClauses(c)
	for _, clause := range clauses {
		ok, err := matchClause(v, clause)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func splitConstraintClauses(c string) []string {
	normalized := strings.ReplaceAll(c, ",", " ")
	return strings.Fields(normalized)
}

func matchClause(v semver, clause string) (bool, error) {
	switch {
	case strings.HasPrefix(clause, "^"):
		return matchCaret(v, strings.TrimPrefix(clause, "^"))
	case strings.HasPrefix(clause, "~"):
		return matchTilde(v, strings.TrimPrefix(clause, "~"))
	case strings.HasPrefix(clause, ">="):
		return compareClause(v, strings.TrimPrefix(clause, ">="), func(cmp int) bool { return cmp >= 0 })
	case strings.HasPrefix(clause, "<="):
		return compareClause(v, strings.TrimPrefix(clause, "<="), func(cmp int) bool { return cmp <= 0 })
	case strings.HasPrefix(clause, ">"):
		return compareClause(v, strings.TrimPrefix(clause, ">"), func(cmp int) bool { return cmp > 0 })
	case strings.HasPrefix(clause, "<"):
		return compareClause(v, strings.TrimPrefix(clause, "<"), func(cmp int) bool { return cmp < 0 })
	default:
		target := strings.TrimPrefix(clause, "=")
		return compareClause(v, target, func(cmp int) bool { return cmp == 0 })
	}
}

func matchCaret(v semver, raw string) (bool, error) {
	base, err := parseSemver(raw)
	if err != nil {
		return false, err
	}
	upper := caretUpperBound(base)
	return compareSemver(v, base) >= 0 && compareSemver(v, upper) < 0, nil
}

func caretUpperBound(base semver) semver {
	if base.major > 0 {
		return semver{major: base.major + 1}
	}
	if base.minor > 0 {
		return semver{minor: base.minor + 1}
	}
	return semver{patch: base.patch + 1}
}

func matchTilde(v semver, raw string) (bool, error) {
	base, err := parseSemver(raw)
	if err != nil {
		return false, err
	}
	upper := semver{major: base.major, minor: base.minor + 1}
	return compareSemver(v, base) >= 0 && compareSemver(v, upper) < 0, nil
}

func compareClause(v semver, raw string, pred func(int) bool) (bool, error) {
	target, err := parseSemver(raw)
	if err != nil {
		return false, err
	}
	return pred(compareSemver(v, target)), nil
}

func parseSemver(raw string) (semver, error) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	trimmed = strings.SplitN(trimmed, "+", 2)[0]
	trimmed = strings.SplitN(trimmed, "-", 2)[0]
	parts := strings.Split(trimmed, ".")
	if len(parts) != 3 {
		return semver{}, fmt.Errorf("invalid semver %q", raw)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil || maj < 0 {
		return semver{}, fmt.Errorf("invalid semver %q", raw)
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil || min < 0 {
		return semver{}, fmt.Errorf("invalid semver %q", raw)
	}
	pat, err := strconv.Atoi(parts[2])
	if err != nil || pat < 0 {
		return semver{}, fmt.Errorf("invalid semver %q", raw)
	}
	return semver{major: maj, minor: min, patch: pat}, nil
}

func compareSemver(a semver, b semver) int {
	if a.major != b.major {
		return cmpInt(a.major, b.major)
	}
	if a.minor != b.minor {
		return cmpInt(a.minor, b.minor)
	}
	return cmpInt(a.patch, b.patch)
}

func cmpInt(a int, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
