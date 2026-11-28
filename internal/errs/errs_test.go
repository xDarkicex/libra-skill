package errs

import (
	"errors"
	"fmt"
	"testing"
)

func TestCodeOf(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "nil is success", err: nil, want: CodeOK},
		{name: "coded error", err: New(CodeRefused, "no"), want: CodeRefused},
		{name: "wrapped coded error keeps its code", err: fmt.Errorf("context: %w", Conflict("stale")), want: CodeConflict},
		{name: "plain error is a failure", err: errors.New("boom"), want: CodeFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CodeOf(tc.err); got != tc.want {
				t.Fatalf("CodeOf(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}

func TestKind(t *testing.T) {
	cases := []struct {
		code int
		want string
	}{
		{code: CodeOK, want: KindOK},
		{code: CodeFailed, want: KindFailed},
		{code: CodeUsage, want: KindUsage},
		{code: CodeNotFound, want: KindNotFound},
		{code: CodeConflict, want: KindConflict},
		{code: CodeRefused, want: KindRefused},
		{code: CodeConfig, want: KindConfig},
		{code: CodeUnreachable, want: KindUnreachable},
		{code: CodeIndeterminate, want: KindIndeterminate},
		{code: 99, want: KindFailed},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			if got := Kind(tc.code); got != tc.want {
				t.Fatalf("Kind(%d) = %q, want %q", tc.code, got, tc.want)
			}
		})
	}
}

func TestConstructorsCarryTheirCode(t *testing.T) {
	cases := []struct {
		name string
		err  *Error
		want int
	}{
		{name: "failed", err: Failed("x"), want: CodeFailed},
		{name: "usage", err: Usage("x"), want: CodeUsage},
		{name: "notfound", err: NotFound("x"), want: CodeNotFound},
		{name: "conflict", err: Conflict("x"), want: CodeConflict},
		{name: "refused", err: Refused("x"), want: CodeRefused},
		{name: "config", err: Config("x"), want: CodeConfig},
		{name: "unreachable", err: Unreachable("x"), want: CodeUnreachable},
		{name: "indeterminate", err: Indeterminate("x"), want: CodeIndeterminate},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err.Code != tc.want {
				t.Fatalf("%s code = %d, want %d", tc.name, tc.err.Code, tc.want)
			}
			if tc.err.Error() != "x" {
				t.Fatalf("%s message = %q, want %q", tc.name, tc.err.Error(), "x")
			}
		})
	}
}

func TestClassifyPreservesTheCode(t *testing.T) {
	err := Classify(fmt.Errorf("wrapped: %w", Refused("not trusted")))
	if got := CodeOf(err); got != CodeRefused {
		t.Fatalf("Classify code = %d, want %d", got, CodeRefused)
	}
	if Classify(nil) != nil {
		t.Fatal("Classify(nil) must stay nil")
	}
}
