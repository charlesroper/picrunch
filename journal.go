package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	journalPrefix = ".picrunch-journal-"
	journalSuffix = ".jsonl"
)

type journalHeader struct {
	Type         string  `json:"type"`
	Mode         string  `json:"mode"`
	InPath       string  `json:"in_path"`
	Target       float64 `json:"target"`
	MaxBytes     int64   `json:"max_bytes"`
	MaxWidth     int     `json:"max_width"`
	Photographic bool    `json:"photographic"`
	Graphic      bool    `json:"graphic"`
	GifLossy     int     `json:"gif_lossy"`
	GifColors    int     `json:"gif_colors"`
	GifVideo     string  `json:"gif_video"`
	InPlace      bool    `json:"in_place"`
	OutDir       string  `json:"out_dir"`
}

type journalEntry struct {
	Type          string     `json:"type"`
	Source        string     `json:"source"`
	SourceSize    int64      `json:"source_size"`
	SourceModTime int64      `json:"source_mod_time"`
	Result        FileResult `json:"result"`
}

type runJournal struct {
	mu      sync.Mutex
	file    *os.File
	path    string
	header  journalHeader
	entries map[string]journalEntry
}

func canonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	// Walk up to the nearest existing ancestor so platforms with short names
	// (Windows 8.3) or parent symlinks yield the same path before and after
	// -out is created.
	var suffix []string
	cur := abs
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

func journalPath(inPath, baseDir string, cfg Config) (string, error) {
	absIn, err := canonicalPath(inPath)
	if err != nil {
		return "", err
	}

	var root, modeKey string
	if cfg.InPlace {
		root = filepath.Clean(baseDir)
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			root = filepath.Clean(resolved)
		}
		modeKey = "in-place"
	} else {
		root, err = canonicalPath(cfg.OutDir)
		if err != nil {
			return "", err
		}
		modeKey = "out:" + root
	}
	sum := sha256.Sum256([]byte(absIn + "\x00" + modeKey))
	return filepath.Join(root, journalPrefix+hex.EncodeToString(sum[:6])+journalSuffix), nil
}

func makeJournalHeader(inPath string, cfg Config) (journalHeader, error) {
	absIn, err := canonicalPath(inPath)
	if err != nil {
		return journalHeader{}, err
	}
	var outDir string
	if !cfg.InPlace {
		outDir, err = canonicalPath(cfg.OutDir)
		if err != nil {
			return journalHeader{}, err
		}
	}
	return journalHeader{
		Type:         "header",
		Mode:         modeName(cfg),
		InPath:       absIn,
		Target:       cfg.Target,
		MaxBytes:     cfg.MaxBytes,
		MaxWidth:     cfg.MaxWidth,
		Photographic: cfg.Photographic,
		Graphic:      cfg.Graphic,
		GifLossy:     cfg.GifLossy,
		GifColors:    cfg.GifColors,
		GifVideo:     cfg.GifVideo,
		InPlace:      cfg.InPlace,
		OutDir:       outDir,
	}, nil
}

func headerMismatch(saved, current journalHeader) string {
	switch {
	case saved.Mode != current.Mode:
		return fmt.Sprintf("mode (%s vs %s)", saved.Mode, current.Mode)
	case saved.InPath != current.InPath:
		return fmt.Sprintf("input (%s vs %s)", saved.InPath, current.InPath)
	case saved.Target != current.Target:
		return fmt.Sprintf("-target (%g vs %g)", saved.Target, current.Target)
	case saved.MaxBytes != current.MaxBytes:
		return fmt.Sprintf("-max-bytes (%d vs %d)", saved.MaxBytes, current.MaxBytes)
	case saved.MaxWidth != current.MaxWidth:
		return fmt.Sprintf("-max-width (%d vs %d)", saved.MaxWidth, current.MaxWidth)
	case saved.Photographic != current.Photographic:
		return fmt.Sprintf("-photographic (%t vs %t)", saved.Photographic, current.Photographic)
	case saved.Graphic != current.Graphic:
		return fmt.Sprintf("-graphic (%t vs %t)", saved.Graphic, current.Graphic)
	case saved.GifLossy != current.GifLossy:
		return fmt.Sprintf("-gif-lossy (%d vs %d)", saved.GifLossy, current.GifLossy)
	case saved.GifColors != current.GifColors:
		return fmt.Sprintf("-gif-colors (%d vs %d)", saved.GifColors, current.GifColors)
	case saved.GifVideo != current.GifVideo:
		return fmt.Sprintf("-gif-video (%q vs %q)", saved.GifVideo, current.GifVideo)
	case saved.InPlace != current.InPlace:
		return fmt.Sprintf("-in-place (%t vs %t)", saved.InPlace, current.InPlace)
	case saved.OutDir != current.OutDir:
		return fmt.Sprintf("-out (%q vs %q)", saved.OutDir, current.OutDir)
	default:
		return ""
	}
}

func openRunJournal(inPath, baseDir string, cfg Config, errOut io.Writer) (*runJournal, error) {
	path, err := journalPath(inPath, baseDir, cfg)
	if err != nil {
		return nil, err
	}
	header, err := makeJournalHeader(inPath, cfg)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	lockErr := tryLockExclusive(f)
	if lockErr != nil && !errors.Is(lockErr, errLockUnsupported) {
		_ = f.Close()
		if errors.Is(lockErr, errLockBusy) {
			return nil, fmt.Errorf("another picrunch run is already active for this target (journal locked: %s)", path)
		}
		return nil, fmt.Errorf("lock journal %s: %w", path, lockErr)
	}
	locked := lockErr == nil

	j := &runJournal{
		file:    f,
		path:    path,
		header:  header,
		entries: make(map[string]journalEntry),
	}
	release := func() {
		if locked {
			unlockAndClose(f)
		} else {
			_ = f.Close()
		}
	}

	if cfg.Resume {
		data, readErr := io.ReadAll(f)
		if readErr != nil {
			release()
			return nil, fmt.Errorf("read journal %s: %w", path, readErr)
		}
		if len(data) == 0 {
			if errOut != nil {
				fmt.Fprintf(errOut, "picrunch: no matching run journal found; starting fresh run\n")
			}
		} else {
			savedHeader, entries, validEnd, hasHeader := parseJournalData(data)
			if !hasHeader {
				if errOut != nil {
					fmt.Fprintf(errOut, "picrunch: run journal is empty or corrupt; starting fresh run\n")
				}
			} else {
				if diff := headerMismatch(savedHeader, header); diff != "" {
					release()
					return nil, fmt.Errorf("cannot -resume: run settings disagree with journal on %s", diff)
				}
				j.entries = entries
				if validEnd < int64(len(data)) {
					if err := f.Truncate(validEnd); err != nil {
						release()
						return nil, fmt.Errorf("truncate journal %s: %w", path, err)
					}
				}
				if _, err := f.Seek(validEnd, io.SeekStart); err != nil {
					release()
					return nil, fmt.Errorf("seek journal %s: %w", path, err)
				}
				return j, nil
			}
		}
	}

	// Start fresh: truncate and write header line.
	if err := f.Truncate(0); err != nil {
		release()
		return nil, fmt.Errorf("truncate journal %s: %w", path, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		release()
		return nil, fmt.Errorf("seek journal %s: %w", path, err)
	}
	if err := j.writeLineLocked(header); err != nil {
		release()
		return nil, fmt.Errorf("write journal header %s: %w", path, err)
	}
	return j, nil
}

// parseJournalData decodes a JSON Lines journal. A truncated or corrupt
// trailing line (such as from a mid-write SIGKILL) is ignored and validEnd
// points right after the last valid newline-terminated record.
func parseJournalData(data []byte) (header journalHeader, entries map[string]journalEntry, validEnd int64, hasHeader bool) {
	entries = make(map[string]journalEntry)
	var pos int64
	for pos < int64(len(data)) {
		rest := data[pos:]
		nl := bytes.IndexByte(rest, '\n')
		if nl < 0 {
			// Incomplete trailing line without newline.
			break
		}
		line := bytes.TrimSpace(rest[:nl])
		nextPos := pos + int64(nl) + 1
		if len(line) == 0 {
			pos = nextPos
			validEnd = nextPos
			continue
		}
		if !hasHeader {
			var h journalHeader
			if err := json.Unmarshal(line, &h); err != nil || h.Type != "header" {
				return journalHeader{}, nil, 0, false
			}
			header = h
			hasHeader = true
			pos = nextPos
			validEnd = nextPos
			continue
		}
		var e journalEntry
		if err := json.Unmarshal(line, &e); err != nil || e.Type != "entry" || e.Source == "" {
			// Stop at the first corrupt trailing line.
			break
		}
		entries[e.Source] = e
		pos = nextPos
		validEnd = nextPos
	}
	return header, entries, validEnd, hasHeader
}

func (j *runJournal) writeLineLocked(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if _, err := j.file.Write(b); err != nil {
		return err
	}
	return j.file.Sync()
}

func (j *runJournal) record(res FileResult, srcSize, srcModTime int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file == nil {
		return nil
	}
	entry := journalEntry{
		Type:          "entry",
		Source:        res.Source,
		SourceSize:    srcSize,
		SourceModTime: srcModTime,
		Result:        res,
	}
	if err := j.writeLineLocked(entry); err != nil {
		return err
	}
	j.entries[res.Source] = entry
	return nil
}

func (j *runJournal) canSkip(src string) (FileResult, bool) {
	j.mu.Lock()
	entry, ok := j.entries[src]
	j.mu.Unlock()
	if !ok {
		return FileResult{}, false
	}
	if fileHasError(entry.Result) {
		return FileResult{}, false
	}
	sz, mt, ok := fileStatFingerprint(src)
	if !ok || sz != entry.SourceSize || mt != entry.SourceModTime {
		return FileResult{}, false
	}
	for _, o := range entry.Result.Outputs {
		if o.Status == statusOptimised || (o.Status == statusSkipped && o.BytesOut > 0) {
			st, err := os.Stat(o.Target)
			if err != nil || st.Size() != o.BytesOut {
				return FileResult{}, false
			}
		}
	}
	if entry.Result.Outputs == nil {
		entry.Result.Outputs = []OutputItem{}
	}
	return entry.Result, true
}

func (j *runJournal) complete() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file == nil {
		return nil
	}
	f := j.file
	j.file = nil
	return removeLockedFile(j.path, f)
}

func (j *runJournal) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file == nil {
		return
	}
	f := j.file
	j.file = nil
	unlockAndClose(f)
}

func fileStatFingerprint(path string) (size, modTimeNano int64, ok bool) {
	st, err := os.Stat(path)
	if err != nil {
		return 0, 0, false
	}
	return st.Size(), st.ModTime().UnixNano(), true
}

func fileHasError(res FileResult) bool {
	if res.Error != "" {
		return true
	}
	for _, o := range res.Outputs {
		if strings.HasPrefix(o.Status, statusErrorPrefix) {
			return true
		}
	}
	return false
}

type progressReporter struct {
	mu      sync.Mutex
	out     io.Writer
	baseDir string
	total   int
	done    int
}

func newProgressReporter(out io.Writer, baseDir string, total int) *progressReporter {
	return &progressReporter{out: out, baseDir: baseDir, total: total}
}

func (p *progressReporter) report(res FileResult, resumed bool) {
	if p == nil || p.out == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done++
	name := res.Source
	if rel, err := filepath.Rel(p.baseDir, res.Source); err == nil && !strings.HasPrefix(rel, "..") {
		name = rel
	}
	switch {
	case resumed:
		fmt.Fprintf(p.out, "picrunch: [%d/%d] %s: resumed\n", p.done, p.total, name)
	case fileHasError(res):
		msg := res.Error
		if msg == "" {
			for _, o := range res.Outputs {
				if m, ok := strings.CutPrefix(o.Status, statusErrorPrefix); ok {
					msg = m
					break
				}
			}
		}
		fmt.Fprintf(p.out, "picrunch: [%d/%d] %s: error: %s\n", p.done, p.total, name, msg)
	default:
		var outBytes int64
		for _, o := range res.Outputs {
			if o.Status == statusOptimised || o.Status == statusSkipped {
				outBytes += o.BytesOut
			}
		}
		fmt.Fprintf(p.out, "picrunch: [%d/%d] %s: %d -> %d bytes (%d outputs)\n", p.done, p.total, name, res.BytesIn, outBytes, len(res.Outputs))
	}
}
