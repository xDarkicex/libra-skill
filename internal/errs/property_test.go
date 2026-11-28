package errs

import (
	"errors"
	"fmt"
	"testing"
	"testing/quick"
)

// maxLayers bounds the wrapping a property test applies.
//
// The layers are arbitrary, but the work they cause is not: an unbounded
// count would spend the test's time wrapping rather than checking.
const maxLayers = 8

// TestPropertyCodeSurvivesWrapping checks that an error keeps its code
// however deeply it is wrapped.
//
// The exit code is a contract that callers branch on, and wrapping is how a
// code travels from the layer that produced it to the layer that reports it.
func TestPropertyCodeSurvivesWrapping(t *testing.T) {
	property := func(code int, layers int, message string) bool {
		if code < CodeOK || code > CodeIndeterminate || layers < 0 || layers > maxLayers {
			return true
		}
		err := error(New(code, "%s", message))
		for i := range layers {
			err = fmt.Errorf("layer %d: %w", i, err)
		}
		return CodeOf(err) == code
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyClassifyPreservesTheCode checks that classifying an error
// keeps the code it already had.
func TestPropertyClassifyPreservesTheCode(t *testing.T) {
	property := func(code int, message string) bool {
		if code < CodeOK || code > CodeIndeterminate {
			return true
		}
		classified := Classify(New(code, "%s", message))
		return CodeOf(classified) == code && Kind(CodeOf(classified)) == Kind(code)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyKindIsStable checks that a code always carries the same kind,
// and that a code outside the taxonomy reads as a plain failure.
func TestPropertyKindIsStable(t *testing.T) {
	property := func(code int) bool {
		if code >= CodeOK && code <= CodeIndeterminate {
			return Kind(code) == Kind(CodeOf(New(code, "x")))
		}
		return Kind(code) == KindFailed
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

// TestPropertyPlainErrorsAreFailures checks that an error with no code of its
// own is a plain failure, however it is wrapped.
func TestPropertyPlainErrorsAreFailures(t *testing.T) {
	property := func(message string, layers int) bool {
		if layers < 0 || layers > maxLayers {
			return true
		}
		err := error(errors.New(message))
		for i := range layers {
			err = fmt.Errorf("layer %d: %w", i, err)
		}
		return CodeOf(err) == CodeFailed && Kind(CodeOf(err)) == KindFailed
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}
