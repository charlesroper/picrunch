.PHONY: guards check check-fast check-release lint-workflows
# guards: gofmt, glossary terms, toolchain pin vs ci.yml, and t.Parallel()
# on every black-box test (allowlisted: TestBlackBoxDoctorUsesToolDirOverride).
guards:
	@test -z "$$(gofmt -l .)"
	@! grep -rniwE 'routes?|tracks?|photo[-_]?like' --include='*.go' .
	@test "$$(awk '/^toolchain /{print $$2}' go.mod | sed 's/^go//')" = "$$(grep -o 'go-version: "[^"]*"' .github/workflows/ci.yml | head -1 | cut -d'"' -f2)"
	@test -z "$$(awk '/^func TestBlackBox/ { if (name != "" && !seen && name != "TestBlackBoxDoctorUsesToolDirOverride") print name; name=$$2; sub(/\(.*/, "", name); seen=0 } index($$0, "t.Parallel()") { seen=1 } END { if (name != "" && !seen && name != "TestBlackBoxDoctorUsesToolDirOverride") print name }' blackbox_test.go)"
	go vet ./...

check: guards
	go test ./...

# Phone gate: same guards plus the -short suite (real-encoder tests
# skipped; they run under full `make check` in CI).
check-fast: guards
	go test -short ./...

# Release-pipeline tests are build-tagged out of the default check (slow
# cross-compiles on the maintainer's phone); CI's release job runs them.
check-release:
	go test -tags=release -run TestRelease -count=1 .

# Workflow lint mirroring CI's check job: same actionlint pin, derived
# from ci.yml so it stays single-sourced there. Not part of `guards`:
# it installs over the network, keeping the phone gate offline.
lint-workflows:
	ver=$$(grep -o 'actionlint@v[0-9.]*' .github/workflows/ci.yml | head -1 | cut -d@ -f2); \
	bin=$$(mktemp -d); trap 'rm -rf "$$bin"' EXIT; \
	test -n "$$ver" && GOBIN="$$bin" go install github.com/rhysd/actionlint/cmd/actionlint@$$ver && "$$bin/actionlint"
