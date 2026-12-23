module github.com/mashiike/experimental-ext-client-tools/examples/go

go 1.26.0

require (
	github.com/a2aproject/a2a-go/v2 v2.9.0
	github.com/mashiike/experimental-ext-client-tools/sdk/go v0.0.0
)

require (
	github.com/google/uuid v1.6.0 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.2 // indirect
	golang.org/x/mod v0.41.0 // indirect
	golang.org/x/sync v0.23.0 // indirect
	golang.org/x/text v0.42.0 // indirect
)

replace github.com/mashiike/experimental-ext-client-tools/sdk/go => ../../sdk/go
