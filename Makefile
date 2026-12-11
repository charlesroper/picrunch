.PHONY: check check-release
check:
	@test -z "$$(gofmt -l .)"
	@! grep -rnwE 'routes?|tracks?' --include='*.go' .
	go vet ./...
	go test ./...

# Release-pipeline tests are build-tagged out of the default check (slow
# cross-compiles on the maintainer's phone); CI's release job runs them.
check-release:
	go test -tags=release -run TestRelease -count=1 .
