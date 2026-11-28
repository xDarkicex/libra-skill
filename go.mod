module github.com/xDarkicex/libra-skill

go 1.25.7

require (
	github.com/spf13/cobra v1.10.2
	github.com/spf13/pflag v1.0.9
	github.com/xDarkicex/lexer v0.1.12
	github.com/xDarkicex/libravdb v1.6.20
	golang.org/x/mod v0.37.0
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/beorn7/perks v1.0.1 // indirect
	github.com/cespare/xxhash/v2 v2.2.0 // indirect
	github.com/golang/protobuf v1.5.3 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/kr/text v0.2.0 // indirect
	github.com/matttproud/golang_protobuf_extensions v1.0.4 // indirect
	github.com/mmcloughlin/avo v0.6.0 // indirect
	github.com/prometheus/client_golang v1.17.0 // indirect
	github.com/prometheus/client_model v0.4.1-0.20230718164431-9a2bf3000d16 // indirect
	github.com/prometheus/common v0.44.0 // indirect
	github.com/prometheus/procfs v0.11.1 // indirect
	github.com/xDarkicex/apexJSON/v2 v2.0.4 // indirect
	github.com/xDarkicex/memory v1.2.9 // indirect
	golang.org/x/sync v0.21.0 // indirect
	golang.org/x/sys v0.46.0 // indirect
	golang.org/x/tools v0.47.0 // indirect
	google.golang.org/protobuf v1.31.0 // indirect
)

// The sibling modules are replaced rather than fetched: a dependency's own
// replace directives are ignored by the go command, so every module that
// builds against the local working copies has to say so itself.
replace github.com/xDarkicex/libravdb => ../libraVDB

replace github.com/xDarkicex/lexer => ../lexer

replace github.com/xDarkicex/apexJSON/v2 => ../apexJSON/v2
