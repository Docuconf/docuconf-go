module github.com/docuconf/docuconf-go/cmd/docuconf

go 1.26.0

// The SDK is pinned by version, not replaced with ../.., so that
// "go install github.com/docuconf/docuconf-go/cmd/docuconf@latest" works.
// After changing the SDK, push and bump it with
// "go get github.com/docuconf/docuconf-go@<commit>".
require (
	cuelang.org/go v0.18.1
	github.com/docuconf/docuconf-go v0.2.1-0.20261116124746-546bada1c79e
)

require (
	cuelabs.dev/go/oci/ociregistry v0.0.0-20261026160121-545c0455168d
	github.com/hashicorp/hcl/v2 v2.26.0
	github.com/opencontainers/go-digest v1.0.1-0.20261015205711-63db54280247
	github.com/opencontainers/image-spec v1.1.1
	github.com/pelletier/go-toml/v2 v2.4.3
	gopkg.in/yaml.v3 v3.0.1
)

require (
	github.com/agext/levenshtein v1.2.1 // indirect
	github.com/apparentlymart/go-textseg/v15 v15.0.0 // indirect
	github.com/apparentlymart/go-textseg/v17 v17.0.1 // indirect
	github.com/caarlos0/env/v11 v11.4.1 // indirect
	github.com/cockroachdb/apd/v3 v3.2.4-0.20261022180432-e9c7a71a8579 // indirect
	github.com/emicklei/proto v1.14.3 // indirect
	github.com/goccy/go-yaml v1.19.3-0.20260407131736-edee2f91616c // indirect
	github.com/google/go-cmp v0.7.1-0.20261029223239-5deca1c7dab7 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mitchellh/go-wordwrap v1.0.1 // indirect
	github.com/protocolbuffers/txtpbfmt v0.0.0-20261013103202-7c8a61a7a736 // indirect
	github.com/rogpeppe/go-internal v1.16.1-0.20261005065351-38c169d642f5 // indirect
	github.com/zclconf/go-cty v1.19.0 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/crypto v0.61.0 // indirect
	golang.org/x/mod v0.43.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/tools v0.53.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	software.sslmate.com/src/go-pkcs12 v0.7.3 // indirect
)
