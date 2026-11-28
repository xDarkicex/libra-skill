package session

import "testing"

func TestMatchConstraintSemverEdgeCases(t *testing.T) {
	cases := []struct {
		name       string
		version    string
		constraint string
		want       bool
		wantErr    bool
	}{
		{"prerelease less than release", "1.0.0-alpha.1", ">=1.0.0", false, false},
		{"prerelease not matched by caret release", "1.1.0-alpha.1", "^1.0.0", false, false},
		{"prerelease not matched by caret upper", "2.0.0-alpha.1", "^1.0.0", false, false},
		{"prerelease matched by prerelease caret same core", "1.0.0-alpha.2", "^1.0.0-alpha.1", true, false},
		{"prerelease ordering alpha.1 vs alpha.2", "1.0.0-alpha.1", ">=1.0.0-alpha.2", false, false},
		{"exact prerelease match", "1.0.0-rc.1", "=1.0.0-rc.1", true, false},
		{"build metadata ignored in exact", "1.2.3+build.42", "1.2.3", true, false},
		{"build metadata ignored in caret", "1.2.3+sha.abc", "^1.2.0", true, false},
		{"two-part version accepted", "1.2", "^1.0.0", true, false},
		{"two-part constraint accepted", "1.2.5", "~1.2", true, false},
		{"zero-major caret minor bump", "0.2.5", "^0.2.0", true, false},
		{"zero-major caret blocks next minor", "0.3.0", "^0.2.0", false, false},
		{"zero-zero caret patch only", "0.0.4", "^0.0.3", false, false},
		{"invalid version errors", "not-a-semver", "^1.0.0", false, true},
		{"invalid constraint errors", "1.0.0", "^bad", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MatchConstraint(tc.version, tc.constraint)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("MatchConstraint(%q, %q) expected error", tc.version, tc.constraint)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("MatchConstraint(%q, %q) = %v, %v; want %v", tc.version, tc.constraint, got, err, tc.want)
			}
		})
	}
}
