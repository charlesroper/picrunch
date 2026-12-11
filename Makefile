.PHONY: check check-fast check-release
check:
	@test -z "$$(gofmt -l .)"
	@! grep -rnwE 'routes?|tracks?' --include='*.go' .
	@test "$$(awk '/^toolchain /{print $$2}' go.mod | sed 's/^go//')" = "$$(grep -o 'go-version: "[^"]*"' .github/workflows/ci.yml | head -1 | cut -d'"' -f2)"
	go vet ./...
	go test ./...

# Phone gate: same guards plus the -short suite (real-encoder tests
# skipped; they run under full `make check` in CI).
check-fast:
	@test -z "$$(gofmt -l .)"
	@! grep -rnwE 'routes?|tracks?' --include='*.go' .
	@test "$$(awk '/^toolchain /{print $$2}' go.mod | sed 's/^go//')" = "$$(grep -o 'go-version: "[^"]*"' .github/workflows/ci.yml | head -1 | cut -d'"' -f2)"
	go vet ./...
	go test -short ./...

# Release-pipeline tests are build-tagged out of the default check (slow
# cross-compiles on the maintainer's phone); CI's release job runs them.
check-release:
	go test -tags=release -run TestRelease -count=1 .
