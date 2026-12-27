.PHONY: guards check check-fast lint-workflows
# guards: gofmt, glossary terms, workflow go-version-file & permissions,
# workflow plain-text logs & GoReleaser CI, ADR index in AGENTS.md,
# and t.Parallel() on every black-box test (allowlisted:
# TestBlackBoxDoctorUsesToolDirOverride).
guards:
	@test -z "$$(gofmt -l .)"
	@! grep -rniwE 'routes?|tracks?|photo[-_]?like' --include='*.go' .
	@! grep -rniE 'target size|size cap|file-size limit|quantised webp|paletted webp' --include='*.go' .
	@! grep -rniE 'target size|size cap|file-size limit|quantised webp|paletted webp' README.md CONTRIBUTING.md docs/using-with-an-agent.md skills/picrunch
	@! grep -rnE '(^|[^[:alnum:]_])(e\.g\.|i\.e\.)' README.md CONTRIBUTING.md docs/using-with-an-agent.md skills/picrunch main.go
	@! grep -rnE '^[[:space:]]*go-version:' .github/workflows/*.yml
	@test -z "$$(awk 'FNR==1{p=0} /^permissions:/{p=1; next} /^[^[:space:]#]/{p=0} p && /contents:[[:space:]]*write/{print FILENAME":"FNR": "$$0}' .github/workflows/*.yml)"
	@for f in .github/workflows/*.yml; do grep -q '^  NO_COLOR: "1"' "$$f" || { echo "$$f: missing workflow-level NO_COLOR"; exit 1; }; done
	@awk 'FNR == 1 { if (NR > 1 && hit && !ci) { print prev ":" st ": GoReleaser step missing CI"; bad = 1 } hit = 0; ci = 0; prev = FILENAME } /^      - / { if (hit && !ci) { print FILENAME ":" st ": GoReleaser step missing CI"; bad = 1 } hit = 0; ci = 0; st = FNR } { line = $$0; sub(/#.*/, "", line); if (line ~ /goreleaser/) hit = 1; if (line ~ /^[[:space:]]*CI:[[:space:]]*""[[:space:]]*/) ci = 1 } END { if (hit && !ci) { print FILENAME ":" st ": GoReleaser step missing CI"; bad = 1 } exit bad }' .github/workflows/*.yml
	@for f in docs/adr/[0-9][0-9][0-9][0-9]-*.md; do b=$$(basename "$$f"); grep -qF "$$b" AGENTS.md || { echo "AGENTS.md: missing ADR pointer $$b"; exit 1; }; done
	@for f in *.go; do case "$$f" in *_test.go) continue;; esac; grep -qF "$$f" AGENTS.md || { echo "AGENTS.md: missing Go module pointer $$f"; exit 1; }; done
	@test -z "$$(awk '/^func TestBlackBox/ { if (name != "" && !seen && name != "TestBlackBoxDoctorUsesToolDirOverride") print name; name=$$2; sub(/\(.*/, "", name); seen=0 } index($$0, "t.Parallel()") { seen=1 } END { if (name != "" && !seen && name != "TestBlackBoxDoctorUsesToolDirOverride") print name }' *_test.go)"
	go vet ./...
	go vet -tags=bench ./...
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./...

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
