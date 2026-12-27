package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func findJournals(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), journalPrefix) && strings.HasSuffix(e.Name(), journalSuffix) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func countFakeCalls(t *testing.T, logPath, tool string) int {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		return 0
	}
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, tool+"\t") || line == tool {
			count++
		}
	}
	return count
}

func TestParseJournalDataTruncatedTrailingLine(t *testing.T) {
	t.Parallel()
	h := journalHeader{Type: "header", Mode: "fast", InPath: "/in", OutDir: "/out"}
	e1 := journalEntry{Type: "entry", Source: "/in/a.png", SourceSize: 100, SourceModTime: 1, Result: FileResult{Source: "/in/a.png", BytesIn: 100, Outputs: []OutputItem{}}}
	e2 := journalEntry{Type: "entry", Source: "/in/b.png", SourceSize: 200, SourceModTime: 2, Result: FileResult{Source: "/in/b.png", BytesIn: 200, Outputs: []OutputItem{}}}

	var buf bytes.Buffer
	hb, _ := json.Marshal(h)
	b1, _ := json.Marshal(e1)
	b2, _ := json.Marshal(e2)
	buf.Write(append(hb, '\n'))
	buf.Write(append(b1, '\n'))
	validEndWant := int64(buf.Len())
	buf.Write(append(b2, '\n'))
	// Corrupt trailing line without newline.
	buf.WriteString(`{"type":"entry","source":"/in/c.p`)

	gotH, gotEntries, gotEnd, hasHeader := parseJournalData(buf.Bytes())
	if !hasHeader || gotH.Mode != "fast" {
		t.Fatalf("unexpected header: has=%v header=%+v", hasHeader, gotH)
	}
	if len(gotEntries) != 2 || gotEntries["/in/a.png"].SourceSize != 100 || gotEntries["/in/b.png"].SourceSize != 200 {
		t.Fatalf("unexpected entries: %+v", gotEntries)
	}
	if gotEnd <= validEndWant {
		t.Fatalf("expected validEnd > %d, got %d", validEndWant, gotEnd)
	}
}

func TestJournalPathDiffersByTargetAndMode(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	out := filepath.Join(root, "out")
	p1, err := journalPath(filepath.Join(root, "a"), root, Config{OutDir: out})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := journalPath(filepath.Join(root, "b"), root, Config{OutDir: out})
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 {
		t.Fatalf("expected different journal paths for different targets, both %s", p1)
	}
	pInPlace, err := journalPath(filepath.Join(root, "a"), filepath.Join(root, "a"), Config{InPlace: true})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(pInPlace) != filepath.Join(root, "a") {
		t.Fatalf("in-place journal dir = %s, want %s", filepath.Dir(pInPlace), filepath.Join(root, "a"))
	}
}

func TestJournalAdvisoryLockRejectsSecondOpen(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	inDir := filepath.Join(dir, "in")
	outDir := filepath.Join(dir, "out")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := Config{OutDir: outDir, Target: 82, GifLossy: 30}
	j1, err := openRunJournal(inDir, inDir, cfg, nil)
	if err != nil {
		t.Fatalf("first openRunJournal failed: %v", err)
	}
	defer j1.close()
	if _, err := openRunJournal(inDir, inDir, cfg, nil); err == nil {
		t.Fatalf("expected second openRunJournal to fail while journal is locked")
	}
}

func TestBlackBoxJournalSurvivesKillAndResumeMatchesUninterrupted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	inDir := filepath.Join(h.work, "in")
	outDir := filepath.Join(h.work, "out")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcA := filepath.Join(inDir, "a.png")
	srcB := filepath.Join(inDir, "b.png")
	if err := os.WriteFile(srcA, bytes.Repeat([]byte("a"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcB, bytes.Repeat([]byte("b"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}

	ready := filepath.Join(h.root, "ready")
	wait := filepath.Join(h.root, "wait")
	t.Cleanup(func() { _ = os.WriteFile(wait, nil, 0o644) })

	// First file completes with oxipng; second file blocks on oxipng until killed.
	h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("oxipng", fakeCfg{Sequence: []fakeResult{
		{Size: int64p(400)},
		{Size: int64p(500), ReadyFile: ready, WaitFile: wait},
	}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})

	cmd := h.command("-jobs", "1", "-out", outDir, inDir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, ready, 10*time.Second)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	if !strings.Contains(stderr.String(), "a.png") {
		t.Fatalf("expected stderr progress line for a.png, got %q", stderr.String())
	}
	journals := findJournals(t, outDir)
	if len(journals) != 1 {
		t.Fatalf("expected 1 journal after kill, got %v", journals)
	}
	jData, err := os.ReadFile(journals[0])
	if err != nil {
		t.Fatal(err)
	}
	_, entries, _, hasHeader := parseJournalData(jData)
	if !hasHeader || len(entries) != 1 || entries[srcA].Result.BytesIn != 1000 {
		t.Fatalf("unexpected journal contents after kill: %s", string(jData))
	}

	// Resume: oxipng succeeds immediately; a.png must NOT be re-encoded.
	h.tools["oxipng"] = &fakeCfg{fakeResult: fakeResult{Size: int64p(500)}}
	h.writeConfig()
	stdout, resumedStderr, code := h.run("-resume", "-jobs", "1", "-out", outDir, inDir)
	if code != 0 {
		t.Fatalf("resume failed: code=%d stderr=%q stdout=%s", code, resumedStderr, stdout)
	}
	var resumedSum Summary
	if err := json.Unmarshal(stdout, &resumedSum); err != nil {
		t.Fatalf("resume manifest: %v\nstdout=%s stderr=%q", err, stdout, resumedStderr)
	}

	if calls := countFakeCalls(t, h.logPath, "oxipng"); calls != 1 {
		logData, _ := os.ReadFile(h.logPath)
		t.Fatalf("expected oxipng called once on resume (only b.png), got %d\nstderr:\n%s\njournal:\n%s\nlog:\n%s\nresumed:\n%+v", calls, resumedStderr, string(jData), string(logData), resumedSum)
	}
	if left := findJournals(t, outDir); len(left) != 0 {
		t.Fatalf("expected journal deleted after resume completion, got %v", left)
	}

	// Compare against a clean uninterrupted run.
	cleanOut := filepath.Join(h.work, "clean")
	h.tools["oxipng"] = &fakeCfg{Sequence: []fakeResult{
		{Size: int64p(400)},
		{Size: int64p(500)},
	}}
	h.writeConfig()
	cleanSum := h.runOK("-jobs", "1", "-out", cleanOut, inDir)

	if resumedSum.OK != cleanSum.OK || resumedSum.Files != cleanSum.Files ||
		resumedSum.BytesIn != cleanSum.BytesIn || resumedSum.BytesOut != cleanSum.BytesOut ||
		resumedSum.MetricTool != cleanSum.MetricTool {
		t.Fatalf("resumed summary %+v != clean summary %+v", resumedSum, cleanSum)
	}
	if len(resumedSum.Items) != len(cleanSum.Items) {
		t.Fatalf("items len mismatch: %d vs %d", len(resumedSum.Items), len(cleanSum.Items))
	}
	for i := range cleanSum.Items {
		if resumedSum.Items[i].Source != cleanSum.Items[i].Source ||
			resumedSum.Items[i].BytesIn != cleanSum.Items[i].BytesIn ||
			len(resumedSum.Items[i].Outputs) != len(cleanSum.Items[i].Outputs) {
			t.Fatalf("item[%d] mismatch: %+v vs %+v", i, resumedSum.Items[i], cleanSum.Items[i])
		}
	}
}

func TestBlackBoxResumeInPlacePreservesBytesInAndSkipsCompleted(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	inDir := filepath.Join(h.work, "in")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	srcA := filepath.Join(inDir, "a.png")
	srcB := filepath.Join(inDir, "b.png")
	if err := os.WriteFile(srcA, bytes.Repeat([]byte("a"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srcB, bytes.Repeat([]byte("b"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}

	ready := filepath.Join(h.root, "ready")
	wait := filepath.Join(h.root, "wait")
	t.Cleanup(func() { _ = os.WriteFile(wait, nil, 0o644) })

	h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("oxipng", fakeCfg{Sequence: []fakeResult{
		{Size: int64p(400)},
		{Size: int64p(500), ReadyFile: ready, WaitFile: wait},
	}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})

	cmd := h.command("-in-place", "-jobs", "1", inDir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, ready, 10*time.Second)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()

	// a.png is already overwritten to 400 bytes on disk.
	assertFileSize(t, srcA, 400)

	h.tools["oxipng"] = &fakeCfg{fakeResult: fakeResult{Size: int64p(500)}}
	h.writeConfig()
	sum := h.runOK("-resume", "-in-place", "-jobs", "1", inDir)

	if calls := countFakeCalls(t, h.logPath, "oxipng"); calls != 1 {
		t.Fatalf("expected oxipng called once on in-place resume, got %d", calls)
	}
	if sum.Items[0].BytesIn != 1000 || sum.Items[0].Outputs[0].BytesOut != 400 || sum.Items[0].Outputs[0].SavedPct != 60 {
		t.Fatalf("expected original bytes_in/saved_pct preserved for a.png, got %+v", sum.Items[0])
	}
	if left := findJournals(t, inDir); len(left) != 0 {
		t.Fatalf("expected in-place journal deleted, got %v", left)
	}
}

func TestBlackBoxResumeValidationAndEdgeCases(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	inDir := filepath.Join(h.work, "in")
	outDir := filepath.Join(h.work, "out")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(inDir, "a.png")
	if err := os.WriteFile(src, bytes.Repeat([]byte("a"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(400)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})

	// -dry-run -resume is a usage error (exit 1).
	if _, _, code := h.run("-dry-run", "-resume", "-out", outDir, inDir); code != 1 {
		t.Fatalf("expected exit 1 for -dry-run -resume, got %d", code)
	}

	// -dry-run writes no journal.
	_ = h.runOK("-dry-run", "-out", outDir, inDir)
	if j := findJournals(t, outDir); len(j) != 0 {
		t.Fatalf("expected no journal on -dry-run, got %v", j)
	}

	// -resume with no existing journal logs note and completes fresh run.
	_, stderr, code := h.run("-resume", "-out", outDir, inDir)
	if code != 0 || !strings.Contains(stderr, "no matching run journal") {
		t.Fatalf("expected fresh run note on missing journal: code=%d stderr=%q", code, stderr)
	}
	if j := findJournals(t, outDir); len(j) != 0 {
		t.Fatalf("expected journal deleted after fresh run, got %v", j)
	}

	// Seed a journal with matching header, then test mismatch (exit 1).
	jPath, err := journalPath(inDir, inDir, Config{OutDir: outDir})
	if err != nil {
		t.Fatal(err)
	}
	hdr, err := makeJournalHeader(inDir, Config{OutDir: outDir, Target: 82, GifLossy: 30})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hb, _ := json.Marshal(hdr)
	if err := os.WriteFile(jPath, append(hb, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, code := h.run("-resume", "-max", "-out", outDir, inDir); code != 1 {
		t.Fatalf("expected exit 1 on header mismatch (-max), got %d", code)
	}

	// Previously errored entry must be retried on -resume.
	errEntry := journalEntry{
		Type:   "entry",
		Source: src,
		Result: FileResult{Source: src, BytesIn: 1000, Outputs: []OutputItem{}, Error: "boom"},
	}
	sz, mt, _ := fileStatFingerprint(src)
	errEntry.SourceSize, errEntry.SourceModTime = sz, mt
	eb, _ := json.Marshal(errEntry)
	if err := os.WriteFile(jPath, append(append(hb, '\n'), append(eb, '\n')...), 0o600); err != nil {
		t.Fatal(err)
	}
	h.writeConfig()
	sum := h.runOK("-resume", "-out", outDir, inDir)
	if !sum.OK || countFakeCalls(t, h.logPath, "oxipng") != 1 {
		t.Fatalf("expected errored item retried on resume: ok=%v calls=%d", sum.OK, countFakeCalls(t, h.logPath, "oxipng"))
	}

	// Deleted output forces re-encode on -resume.
	okEntry := journalEntry{
		Type:          "entry",
		Source:        src,
		SourceSize:    sz,
		SourceModTime: mt,
		Result: FileResult{
			Source:  src,
			BytesIn: 1000,
			Outputs: []OutputItem{{Target: filepath.Join(outDir, "a.png"), Format: "png", BytesOut: 400, Status: statusOptimised}},
		},
	}
	ob, _ := json.Marshal(okEntry)
	_ = os.Remove(filepath.Join(outDir, "a.png"))
	if err := os.WriteFile(jPath, append(append(hb, '\n'), append(ob, '\n')...), 0o600); err != nil {
		t.Fatal(err)
	}
	h.writeConfig()
	_ = h.runOK("-resume", "-out", outDir, inDir)
	if calls := countFakeCalls(t, h.logPath, "oxipng"); calls != 1 {
		t.Fatalf("expected deleted output to trigger re-encode, got %d calls", calls)
	}

	// Truncated trailing line is ignored and valid entry is skipped.
	_ = os.WriteFile(filepath.Join(outDir, "a.png"), bytes.Repeat([]byte("x"), 400), 0o644)
	var jBuf bytes.Buffer
	jBuf.Write(append(hb, '\n'))
	jBuf.Write(append(ob, '\n'))
	jBuf.WriteString(`{"type":"entry","broken`)
	if err := os.WriteFile(jPath, jBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	h.writeConfig()
	_ = h.runOK("-resume", "-out", outDir, inDir)
	if calls := countFakeCalls(t, h.logPath, "oxipng"); calls != 0 {
		t.Fatalf("expected valid entry skipped despite truncated trailing line, got %d calls", calls)
	}

	// Modified source file (size/mtime) forces re-encode on -resume.
	if err := os.WriteFile(src, bytes.Repeat([]byte("a"), 1100), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jPath, append(append(hb, '\n'), append(ob, '\n')...), 0o600); err != nil {
		t.Fatal(err)
	}
	h.writeConfig()
	_ = h.runOK("-resume", "-out", outDir, inDir)
	if calls := countFakeCalls(t, h.logPath, "oxipng"); calls != 1 {
		t.Fatalf("expected modified source to trigger re-encode, got %d calls", calls)
	}
}

func TestBlackBoxJournalDeletedOnExit2(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	inDir := filepath.Join(h.work, "in")
	outDir := filepath.Join(h.work, "out")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "a.png"), bytes.Repeat([]byte("a"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "a.jpg"), bytes.Repeat([]byte("b"), 1000), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, code := h.run("-out", outDir, inDir)
	if code != 2 {
		t.Fatalf("expected exit 2 on collision, got %d", code)
	}
	if j := findJournals(t, outDir); len(j) != 0 {
		t.Fatalf("expected journal deleted on exit 2, got %v", j)
	}
}

func TestBlackBoxJournalConcurrentDifferentTargetsAndSameTargetBusy(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	dirA := filepath.Join(h.work, "dirA")
	dirB := filepath.Join(h.work, "dirB")
	outDir := filepath.Join(h.work, "out")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, filepath.Base(d)+".png"), bytes.Repeat([]byte("a"), 1000), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ready := filepath.Join(h.root, "ready")
	release := filepath.Join(h.root, "release")
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o644) })
	h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("oxipng", fakeCfg{ByOutput: map[string]fakeResult{
		"oxi.png": {Size: int64p(400), ReadyFile: ready, WaitFile: release},
	}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})

	// Start run 1 on dirA and hold it active.
	cmd1 := h.command("-out", outDir, dirA)
	if err := cmd1.Start(); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, ready, 10*time.Second)

	// Concurrent identical run on dirA must fail fast (exit 1).
	_, stderr, code := h.run("-out", outDir, dirA)
	if code != 1 || !strings.Contains(stderr, "already active") {
		_ = os.WriteFile(release, nil, 0o644)
		_ = cmd1.Wait()
		t.Fatalf("expected busy journal error (exit 1), got code=%d stderr=%q", code, stderr)
	}

	// Release dirA and verify concurrent run on dirB uses a different journal path.
	_ = os.WriteFile(release, nil, 0o644)
	if err := cmd1.Wait(); err != nil {
		t.Fatalf("run 1 failed: %v", err)
	}
	pA, _ := journalPath(dirA, dirA, Config{OutDir: outDir})
	pB, _ := journalPath(dirB, dirB, Config{OutDir: outDir})
	if pA == pB {
		t.Fatalf("expected distinct journals for dirA and dirB, got %s", pA)
	}
}
