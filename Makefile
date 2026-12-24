.PHONY: guards check check-fast lint-workflows
# guards: gofmt, glossary terms, workflow go-version-file & permissions,
# and t.Parallel() on every black-box test (allowlisted:
# TestBlackBoxDoctorUsesToolDirOverride).
guards:
	@test -z "$$(gofmt -l .)"
	@! grep -rniwE 'routes?|tracks?|photo[-_]?like' --include='*.go' .
	@! grep -rnE '^[[:space:]]*go-version:' .github/workflows/*.yml
	@test -z "$$(awk 'FNR==1{p=0} /^permissions:/{p=1; next} /^[^[:space:]#]/{p=0} p && /contents:[[:space:]]*write/{print FILENAME":"FNR": "$$0}' .github/workflows/*.yml)"
	@test -z "$$(awk '/^func TestBlackBox/ { if (name != "" && !seen && name != "TestBlackBoxDoctorUsesToolDirOverride") print name; name=$$2; sub(/\(.*/, "", name); seen=0 } index($$0, "t.Parallel()") { seen=1 } END { if (name != "" && !seen && name != "TestBlackBoxDoctorUsesToolDirOverride") print name }' blackbox_test.go)"
	go vet ./...
	go vet -tags=bench ./...

check: guards
	go test ./...
	go test -tags=bench -short -run '^TestBench' .

# Phone gate: same guards plus the -short suite (real-encoder tests
# skipped; they run under full `make check` in CI).
check-fast: guards
	go test -short ./...
	go test -tags=bench -short -run '^TestBench' .

# Workflow lint mirroring CI's check job: same actionlint pin, derived
# from ci.yml so it stays single-sourced there. Not part of `guards`:
# it installs over the network, keeping the phone gate offline.
lint-workflows:
	ver=$$(grep -o 'actionlint@v[0-9.]*' .github/workflows/ci.yml | head -1 | cut -d@ -f2); \
	bin=$$(mktemp -d); trap 'rm -rf "$$bin"' EXIT; \
	test -n "$$ver" && GOBIN="$$bin" go install github.com/rhysd/actionlint/cmd/actionlint@$$ver && "$$bin/actionlint"
