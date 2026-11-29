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
		{name: "prerelease less than release", version: "1.0.0-alpha.1", constraint: ">=1.0.0", want: false, wantErr: false},
		{name: "prerelease not matched by caret release", version: "1.1.0-alpha.1", constraint: "^1.0.0", want: false, wantErr: false},
		{name: "prerelease not matched by caret upper", version: "2.0.0-alpha.1", constraint: "^1.0.0", want: false, wantErr: false},
		{name: "prerelease matched by prerelease caret same core", version: "1.0.0-alpha.2", constraint: "^1.0.0-alpha.1", want: true, wantErr: false},
		{name: "prerelease ordering alpha.1 vs alpha.2", version: "1.0.0-alpha.1", constraint: ">=1.0.0-alpha.2", want: false, wantErr: false},
		{name: "exact prerelease match", version: "1.0.0-rc.1", constraint: "=1.0.0-rc.1", want: true, wantErr: false},
		{name: "build metadata ignored in exact", version: "1.2.3+build.42", constraint: "1.2.3", want: true, wantErr: false},
		{name: "build metadata ignored in caret", version: "1.2.3+sha.abc", constraint: "^1.2.0", want: true, wantErr: false},
		{name: "two-part version accepted", version: "1.2", constraint: "^1.0.0", want: true, wantErr: false},
		{name: "two-part constraint accepted", version: "1.2.5", constraint: "~1.2", want: true, wantErr: false},
		{name: "zero-major caret minor bump", version: "0.2.5", constraint: "^0.2.0", want: true, wantErr: false},
		{name: "zero-major caret blocks next minor", version: "0.3.0", constraint: "^0.2.0", want: false, wantErr: false},
		{name: "zero-zero caret patch only", version: "0.0.4", constraint: "^0.0.3", want: false, wantErr: false},
		{name: "invalid version errors", version: "not-a-semver", constraint: "^1.0.0", want: false, wantErr: true},
		{name: "invalid constraint errors", version: "1.0.0", constraint: "^bad", want: false, wantErr: true},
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
