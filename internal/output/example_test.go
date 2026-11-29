package output_test

import (
	"bytes"
	"fmt"

	"github.com/xDarkicex/libra-skill/internal/output"
)

func ExamplePrinter_OK() {
	var out, errOut bytes.Buffer
	p := output.NewPrinter(&out, &errOut, true)
	_ = p.OK("list", output.Result{
		Data: map[string]int{"count": 2},
		Text: "2 skills",
	})
	fmt.Print(out.String())
	// Output:
	// {
	//   "protocol_version": "1",
	//   "command": "list",
	//   "ok": true,
	//   "data": {
	//     "count": 2
	//   }
	// }
}
