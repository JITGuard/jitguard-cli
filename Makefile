VERSION ?= 0.1.0

.PHONY: build test vet fmt release snapshot check

build:
	go build ./...

test:
	go test ./...

vet:
	go vet ./...

fmt:
	test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }

# Build and publish a GitHub Release from the current tag (requires goreleaser).
# Normal releases are produced by .github/workflows/release.yml, not this target.
release:
	goreleaser release --clean

# Build release-shaped artifacts locally without publishing.
snapshot:
	goreleaser release --snapshot --clean

# Validate the release tooling configuration.
check:
	goreleaser check
