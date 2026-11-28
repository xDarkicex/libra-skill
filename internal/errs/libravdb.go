package errs

import (
	"errors"

	"github.com/xDarkicex/libravdb/libravdb"
)

// sqlCodeByCode maps a libraVDB SQL error code onto the exit taxonomy.
//
// The mapping is a table rather than a chain of cases because the SQL layer
// reports its own vocabulary: an undefined table is a lookup that matched
// nothing, an integrity violation is a conflict, and an unsupported feature
// is a refusal.
var sqlCodeByCode = map[string]int{
	libravdb.SQLErrorUndefinedTable:         CodeNotFound,
	libravdb.SQLErrorUndefinedColumn:        CodeNotFound,
	libravdb.SQLErrorSyntax:                 CodeUsage,
	libravdb.SQLErrorInvalidParameter:       CodeUsage,
	libravdb.SQLErrorUnsupported:            CodeRefused,
	libravdb.SQLErrorUnsupportedTemporalAgg: CodeRefused,
	libravdb.SQLErrorIntegrity:              CodeConflict,
	libravdb.SQLErrorStorage:                CodeFailed,
}

// FromLibraVDB maps a libraVDB error onto the exit taxonomy.
//
// SPEC.md fixes the mapping: SQL errors are classified by their stable code,
// and the library's sentinel errors by identity. An error the taxonomy does
// not know about is a plain failure.
func FromLibraVDB(err error) error {
	if err == nil {
		return nil
	}
	if code, known := libraVDBCode(err); known {
		return New(code, "%v", err)
	}
	return New(CodeFailed, "%v", err)
}

// libraVDBCode returns the exit code for a libraVDB error, if the taxonomy
// knows one.
func libraVDBCode(err error) (int, bool) {
	switch {
	case errors.Is(err, libravdb.ErrRecordNotFound):
		return CodeNotFound, true
	case errors.Is(err, libravdb.ErrVersionConflict):
		return CodeConflict, true
	case errors.Is(err, libravdb.ErrRetentionExpired):
		return CodeIndeterminate, true
	case errors.Is(err, libravdb.ErrDatabaseClosed):
		return CodeFailed, true
	}
	return sqlCode(err)
}

// sqlCode returns the exit code for a classified SQL error, if the taxonomy
// knows one.
func sqlCode(err error) (int, bool) {
	sqlErr := libravdb.AsSQLError(err)
	if sqlErr == nil {
		return 0, false
	}
	code, known := sqlCodeByCode[sqlErr.Code]
	return code, known
}
