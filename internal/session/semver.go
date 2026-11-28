package session

import (
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

// MatchConstraint checks whether version satisfies a SemVer 2.0.0 constraint
// using golang.org/x/mod/semver.
//
// Supported forms: empty / "*", exact ("1.2.3", "=1.2.3", "v1.2"), comparators
// (">=1.0.0", ">1.0.0", "<=2.0.0", "<2.0.0", comma/space-separated ranges),
// caret ("^1.2.3", "^0.2.3", "^1.2"), and tilde ("~1.2.3", "~1.2").
//
// Prerelease versions only match a range clause whose base carries a prerelease
// on the same major.minor.patch (standard SemVer 2.0.0 range semantics).
func MatchConstraint(version string, constraint string) (bool, error) {
	c := strings.TrimSpace(constraint)
	if c == "" || c == "*" {
		return true, nil
	}
	v, err := normalizeSemver(version)
	if err != nil {
		return false, err
	}
	for _, clause := range splitConstraintClauses(c) {
		ok, err := matchClause(v, clause)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func splitConstraintClauses(c string) []string {
	return strings.Fields(strings.ReplaceAll(c, ",", " "))
}

func matchClause(v string, clause string) (bool, error) {
	switch {
	case strings.HasPrefix(clause, "^"):
		return matchCaret(v, strings.TrimPrefix(clause, "^"))
	case strings.HasPrefix(clause, "~"):
		return matchTilde(v, strings.TrimPrefix(clause, "~"))
	case strings.HasPrefix(clause, ">="):
		return compareClause(v, strings.TrimPrefix(clause, ">="), false, func(cmp int) bool { return cmp >= 0 })
	case strings.HasPrefix(clause, "<="):
		return compareClause(v, strings.TrimPrefix(clause, "<="), false, func(cmp int) bool { return cmp <= 0 })
	case strings.HasPrefix(clause, ">"):
		return compareClause(v, strings.TrimPrefix(clause, ">"), false, func(cmp int) bool { return cmp > 0 })
	case strings.HasPrefix(clause, "<"):
		return compareClause(v, strings.TrimPrefix(clause, "<"), false, func(cmp int) bool { return cmp < 0 })
	default:
		target := strings.TrimPrefix(clause, "=")
		return compareClause(v, target, true, func(cmp int) bool { return cmp == 0 })
	}
}

func matchCaret(v string, raw string) (bool, error) {
	base, err := normalizeSemver(raw)
	if err != nil {
		return false, err
	}
	if !prereleaseAllowed(v, base, false) {
		return false, nil
	}
	upper, err := caretUpperBound(base)
	if err != nil {
		return false, err
	}
	return semver.Compare(v, base) >= 0 && semver.Compare(v, upper) < 0, nil
}

func matchTilde(v string, raw string) (bool, error) {
	base, err := normalizeSemver(raw)
	if err != nil {
		return false, err
	}
	if !prereleaseAllowed(v, base, false) {
		return false, nil
	}
	maj, min, _, err := parseCoreParts(base)
	if err != nil {
		return false, err
	}
	upper := fmt.Sprintf("v%d.%d.0", maj, min+1)
	return semver.Compare(v, base) >= 0 && semver.Compare(v, upper) < 0, nil
}

func compareClause(v string, raw string, exact bool, pred func(int) bool) (bool, error) {
	target, err := normalizeSemver(raw)
	if err != nil {
		return false, err
	}
	if !prereleaseAllowed(v, target, exact) {
		return false, nil
	}
	return pred(semver.Compare(v, target)), nil
}

// prereleaseAllowed enforces SemVer 2.0.0 prerelease range semantics:
// a prerelease candidate v only matches a range comparator if the comparator
// explicitly declares a prerelease on the same major.minor.patch tuple.
func prereleaseAllowed(v string, target string, exact bool) bool {
	if exact || semver.Prerelease(v) == "" {
		return true
	}
	if semver.Prerelease(target) == "" {
		return false
	}
	return coreTuple(v) == coreTuple(target)
}

func coreTuple(v string) string {
	noBuild := strings.TrimSuffix(v, semver.Build(v))
	return strings.TrimSuffix(noBuild, semver.Prerelease(v))
}

func caretUpperBound(base string) (string, error) {
	maj, min, pat, err := parseCoreParts(base)
	if err != nil {
		return "", err
	}
	if maj > 0 {
		return fmt.Sprintf("v%d.0.0", maj+1), nil
	}
	if min > 0 {
		return fmt.Sprintf("v0.%d.0", min+1), nil
	}
	return fmt.Sprintf("v0.0.%d", pat+1), nil
}

func normalizeSemver(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("invalid semver %q", raw)
	}
	if !strings.HasPrefix(s, "v") {
		s = "v" + s
	}
	if !semver.IsValid(s) {
		return "", fmt.Errorf("invalid semver %q", raw)
	}
	return semver.Canonical(s), nil
}

func parseCoreParts(canonical string) (int, int, int, error) {
	core := strings.TrimPrefix(coreTuple(canonical), "v")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("invalid canonical semver %q", canonical)
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, 0, 0, err
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, 0, 0, err
	}
	pat, err := strconv.Atoi(parts[2])
	if err != nil {
		return 0, 0, 0, err
	}
	return maj, min, pat, nil
}
