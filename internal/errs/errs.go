// Package errs defines libra-skill's sentinel errors and process exit codes.
//
// The exit code is a contract. Agents and scripts branch on it, so a code
// never changes meaning and a meaning never gets two codes. The taxonomy
// separates the failure kinds a caller can act on differently: a refusal is
// the store saying no, a conflict is a stale revision, and an indeterminate
// result is a question that could not be answered.
//
// The eight codes are the ones SPEC.md fixes (§14).
package errs

import (
	"errors"
	"fmt"
)

// Error is a coded error.
type Error struct {
	Code int
	Desc string
}

// Error implements the error interface.
func (e *Error) Error() string { return e.Desc }

// ExitCode exposes a coded error to CodeOf, including through wrapping.
func (e *Error) ExitCode() int { return e.Code }

// The exit codes.
const (
	// CodeOK is success, including a match that matched nothing.
	CodeOK = 0
	// CodeFailed is an operation that failed for a reason with no more
	// specific code.
	CodeFailed = 1
	// CodeUsage is a malformed invocation: unknown subcommand, missing
	// flag, invalid argument.
	CodeUsage = 2
	// CodeNotFound is a lookup that matched nothing.
	CodeNotFound = 3
	// CodeConflict is a lost update or a stale expectation: a revision
	// mismatch, a duplicate identifier, an ambiguous transition.
	CodeConflict = 4
	// CodeRefused is a write the store declined on purpose.
	CodeRefused = 5
	// CodeConfig is malformed input or a failed validation: bad YAML, a
	// broken DAG, a dependency cycle.
	CodeConfig = 6
	// CodeUnreachable is a lock or dependency that could not be contacted.
	CodeUnreachable = 7
	// CodeIndeterminate is a question that could not be answered: expired
	// retention, a script that timed out, an uncertain cleanup.
	CodeIndeterminate = 8
)

// The kinds a failure may carry.
//
// A kind is the stable name of an exit code's meaning. It is what an agent
// reads to tell a refusal from a conflict without parsing the message, so it
// never changes meaning either.
const (
	KindOK            = "ok"
	KindFailed        = "failed"
	KindUsage         = "usage"
	KindNotFound      = "notfound"
	KindConflict      = "conflict"
	KindRefused       = "refused"
	KindConfig        = "config"
	KindUnreachable   = "unreachable"
	KindIndeterminate = "indeterminate"
)

// kindByCode maps an exit code to its stable kind.
var kindByCode = map[int]string{
	CodeOK:            KindOK,
	CodeFailed:        KindFailed,
	CodeUsage:         KindUsage,
	CodeNotFound:      KindNotFound,
	CodeConflict:      KindConflict,
	CodeRefused:       KindRefused,
	CodeConfig:        KindConfig,
	CodeUnreachable:   KindUnreachable,
	CodeIndeterminate: KindIndeterminate,
}

// New builds a coded error.
func New(code int, format string, args ...any) *Error {
	return &Error{Code: code, Desc: fmt.Sprintf(format, args...)}
}

// Failed builds a failed error.
func Failed(format string, args ...any) *Error { return New(CodeFailed, format, args...) }

// Usage builds a usage error.
func Usage(format string, args ...any) *Error { return New(CodeUsage, format, args...) }

// NotFound builds a notfound error.
func NotFound(format string, args ...any) *Error { return New(CodeNotFound, format, args...) }

// Conflict builds a conflict error.
func Conflict(format string, args ...any) *Error { return New(CodeConflict, format, args...) }

// Refused builds a refused error.
func Refused(format string, args ...any) *Error { return New(CodeRefused, format, args...) }

// Config builds a config error.
func Config(format string, args ...any) *Error { return New(CodeConfig, format, args...) }

// Unreachable builds an unreachable error.
func Unreachable(format string, args ...any) *Error { return New(CodeUnreachable, format, args...) }

// Indeterminate builds an indeterminate error.
func Indeterminate(format string, args ...any) *Error { return New(CodeIndeterminate, format, args...) }

// CodeOf returns the exit code for err, defaulting to CodeFailed.
func CodeOf(err error) int {
	if err == nil {
		return CodeOK
	}
	var coded interface{ ExitCode() int }
	if errors.As(err, &coded) {
		return coded.ExitCode()
	}
	return CodeFailed
}

// Kind returns the stable name of an exit code's meaning.
func Kind(code int) string {
	if kind, known := kindByCode[code]; known {
		return kind
	}
	return KindFailed
}

// Classify preserves a typed failure's code at an application boundary.
func Classify(err error) error {
	if err == nil {
		return nil
	}
	return New(CodeOf(err), "%v", err)
}
