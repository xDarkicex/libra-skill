package errs

import (
	"fmt"
	"testing"
)

// FuzzCodeOf checks that an error keeps its code however it is built and
// wrapped.
//
// The exit code is a contract: a caller branches on it, so it must not
// depend on the message, the wrapping, or the layer that produced it.
func FuzzCodeOf(f *testing.F) {
	f.Add("boom", 2)
	f.Add("", 8)
	f.Add("multi\nline", 4)

	f.Fuzz(func(t *testing.T, message string, code int) {
		if code < CodeOK || code > CodeIndeterminate {
			return
		}
		err := error(New(code, "%s", message))
		if CodeOf(err) != code {
			t.Fatalf("code = %d, want %d", CodeOf(err), code)
		}
		wrapped := fmt.Errorf("outer: %w", err)
		if CodeOf(wrapped) != code {
			t.Fatalf("wrapped code = %d, want %d", CodeOf(wrapped), code)
		}
		classified := Classify(wrapped)
		if CodeOf(classified) != code {
			t.Fatalf("classified code = %d, want %d", CodeOf(classified), code)
		}
		if Kind(CodeOf(classified)) != Kind(code) {
			t.Fatalf("kind = %q, want %q", Kind(CodeOf(classified)), Kind(code))
		}
	})
}
