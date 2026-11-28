package errs

import (
	"errors"
	"fmt"
	"testing"

	"github.com/xDarkicex/libravdb/libravdb"
)

func TestFromLibraVDBSentinels(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "record not found", err: libravdb.ErrRecordNotFound, want: CodeNotFound},
		{name: "version conflict", err: libravdb.ErrVersionConflict, want: CodeConflict},
		{name: "retention expired", err: libravdb.ErrRetentionExpired, want: CodeIndeterminate},
		{name: "database closed", err: libravdb.ErrDatabaseClosed, want: CodeFailed},
		{name: "wrapped sentinel", err: fmt.Errorf("read: %w", libravdb.ErrRecordNotFound), want: CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CodeOf(FromLibraVDB(tc.err)); got != tc.want {
				t.Fatalf("code = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestFromLibraVDBSQLErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{name: "undefined table", err: errors.New("table lock_rules not found"), want: CodeNotFound},
		{name: "undefined column", err: errors.New("column risk not found"), want: CodeNotFound},
		{name: "syntax error", err: errors.New("parse error near from"), want: CodeUsage},
		{name: "integrity violation", err: errors.New("duplicate key value"), want: CodeConflict},
		{name: "unsupported feature", err: errors.New("unsupported feature for query"), want: CodeRefused},
		{name: "unknown error", err: errors.New("something else entirely"), want: CodeFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CodeOf(FromLibraVDB(tc.err)); got != tc.want {
				t.Fatalf("code = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestFromLibraVDBKeepsNil(t *testing.T) {
	if err := FromLibraVDB(nil); err != nil {
		t.Fatalf("FromLibraVDB(nil) = %v, want nil", err)
	}
}
