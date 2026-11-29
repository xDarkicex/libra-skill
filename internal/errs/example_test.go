package errs_test

import (
	"fmt"

	"github.com/xDarkicex/libra-skill/internal/errs"
)

func ExampleCodeOf() {
	err := errs.Conflict("session %s is stale", "sess_123")
	code := errs.CodeOf(err)
	fmt.Println(code, errs.Kind(code))
	// Output:
	// 4 conflict
}

func ExampleNotFound() {
	err := errs.NotFound("skill %q not found", "deploy")
	fmt.Println(errs.CodeOf(err), err.Error())
	// Output:
	// 3 skill "deploy" not found
}
