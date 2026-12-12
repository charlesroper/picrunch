package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type icoFrame struct {
	Width      uint8
	Height     uint8
	ColorCount uint8
	Reserved   uint8
	Planes     uint16
	BitCount   uint16
	Payload    []byte
}

var pngSig = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

func isPNGPayload(b []byte) bool {
	return len(b) >= len(pngSig) && bytes.Equal(b[:len(pngSig)], pngSig)
}

func parseICO(data []byte) ([]icoFrame, error) {
	if len(data) < 6 {
		return nil, errors.New("ico header too short")
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	icoType := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if reserved != 0 || icoType != 1 || count == 0 {
		return nil, errors.New("invalid ico header")
	}
	if len(data) < 6+count*16 {
		return nil, errors.New("truncated ico directory")
	}
	frames := make([]icoFrame, 0, count)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		size := binary.LittleEndian.Uint32(data[off+8 : off+12])
		imgOff := binary.LittleEndian.Uint32(data[off+12 : off+16])
		if uint64(imgOff)+uint64(size) > uint64(len(data)) || size == 0 {
			return nil, fmt.Errorf("invalid ico frame %d bounds", i)
		}
		payload := make([]byte, size)
		copy(payload, data[imgOff:imgOff+size])
		frames = append(frames, icoFrame{
			Width:      data[off],
			Height:     data[off+1],
			ColorCount: data[off+2],
			Reserved:   data[off+3],
			Planes:     binary.LittleEndian.Uint16(data[off+4 : off+6]),
			BitCount:   binary.LittleEndian.Uint16(data[off+6 : off+8]),
			Payload:    payload,
		})
	}
	return frames, nil
}

func packICO(frames []icoFrame) []byte {
	headerLen := 6 + len(frames)*16
	total := headerLen
	for _, f := range frames {
		total += len(f.Payload)
	}
	out := make([]byte, total)
	binary.LittleEndian.PutUint16(out[0:2], 0)
	binary.LittleEndian.PutUint16(out[2:4], 1)
	binary.LittleEndian.PutUint16(out[4:6], uint16(len(frames)))

	dataOff := headerLen
	for i, f := range frames {
		off := 6 + i*16
		out[off] = f.Width
		out[off+1] = f.Height
		out[off+2] = f.ColorCount
		out[off+3] = f.Reserved
		binary.LittleEndian.PutUint16(out[off+4:off+6], f.Planes)
		binary.LittleEndian.PutUint16(out[off+6:off+8], f.BitCount)
		binary.LittleEndian.PutUint32(out[off+8:off+12], uint32(len(f.Payload)))
		binary.LittleEndian.PutUint32(out[off+12:off+16], uint32(dataOff))
		copy(out[dataOff:dataOff+len(f.Payload)], f.Payload)
		dataOff += len(f.Payload)
	}
	return out
}

func extractBMPFrameToPNG(frame icoFrame, frameDir string, reg *toolRegistry) string {
	if !reg.Has(toolIcotool) && !reg.Has(toolMagick) {
		return ""
	}
	singlePath := filepath.Join(frameDir, "single.ico")
	if err := os.WriteFile(singlePath, packICO([]icoFrame{frame}), 0o644); err != nil {
		return ""
	}
	if reg.Has(toolIcotool) {
		if _, _, code, err := reg.Run(reg.Path(toolIcotool), "-x", "-o", frameDir, singlePath); err == nil && code == 0 {
			matches, _ := filepath.Glob(filepath.Join(frameDir, "*.png"))
			if len(matches) > 0 {
				return matches[0]
			}
		}
	}
	if reg.Has(toolMagick) {
		outPNG := filepath.Join(frameDir, "extracted.png")
		if runToFile(reg, outPNG, toolMagick, singlePath, outPNG) {
			return outPNG
		}
	}
	return ""
}

func handleICO(origSrc, _, destDir, stem, _, tmpDir string, bytesIn int64, cfg Config, reg *toolRegistry, threads int) []OutputItem {
	icoDest := filepath.Join(destDir, stem+".ico")
	raw, err := os.ReadFile(origSrc)
	if err != nil {
		return []OutputItem{outputError(icoDest, "ico", "", err)}
	}
	frames, err := parseICO(raw)
	if err != nil {
		return []OutputItem{outputError(icoDest, "ico", "", err)}
	}

	convertedBMP := 0
	for i := range frames {
		frameDir := filepath.Join(tmpDir, fmt.Sprintf("ico-%d", i))
		if err := os.MkdirAll(frameDir, 0o755); err != nil {
			continue
		}
		var srcPNG string
		wasBMP := !isPNGPayload(frames[i].Payload)
		if !wasBMP {
			srcPNG = filepath.Join(frameDir, "in.png")
			if err := os.WriteFile(srcPNG, frames[i].Payload, 0o644); err != nil {
				continue
			}
		} else {
			srcPNG = extractBMPFrameToPNG(frames[i], frameDir, reg)
		}
		if srcPNG == "" {
			continue
		}
		optPath, _, _ := optimisePNG(srcPNG, frameDir, cfg, reg, threads)
		if optPath == "" {
			continue
		}
		optBytes, err := os.ReadFile(optPath)
		if err != nil || len(optBytes) == 0 || len(optBytes) >= len(frames[i].Payload) {
			continue
		}
		frames[i].Payload = optBytes
		if wasBMP {
			frames[i].ColorCount = 0
			frames[i].Planes = 1
			frames[i].BitCount = 32
			convertedBMP++
		}
	}

	repacked := packICO(frames)
	outPath := filepath.Join(tmpDir, "opt.ico")
	if err := os.WriteFile(outPath, repacked, 0o644); err != nil {
		return []OutputItem{outputError(icoDest, "ico", "", err)}
	}
	pipe := "ico-png-repack"
	if cfg.Lossless {
		pipe = "ico-lossless-repack"
	} else if convertedBMP > 0 {
		pipe = "ico-bmp-to-png+repack"
	}
	return []OutputItem{commitOrKeep(origSrc, outPath, icoDest, "ico", pipe, bytesIn, 0, cfg.InPlace)}
}
