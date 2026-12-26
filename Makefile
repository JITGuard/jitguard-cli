.PHONY: build test vet fmt release snapshot check

build:
	go build ./...

test:
	go test ./...

vet:
	go vet ./...

fmt:
	test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }

# Build and publish a GitHub Release locally; normal releases run in .github/workflows/release.yml.
release:
	goreleaser release --clean

# Build release-shaped artifacts locally without publishing.
snapshot:
	goreleaser release --snapshot --clean --skip=publish --skip=announce

# Validate the release tooling configuration.
check:
	goreleaser check
