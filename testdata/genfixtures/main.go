// Regenerates the synthetic fixtures in testdata/fixtures (deterministic:
// fixed seeds, no timestamps). Run from the repo root:
//
//	go run ./testdata/genfixtures
//
// flat.png carries a tEXt padding chunk so fake-tool sizes in
// blackbox_test.go have headroom below the source size.
package main

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
)

func must(what string, err error) {
	if err != nil {
		panic(what + ": " + err.Error())
	}
}

func insertTextChunk(pngBytes []byte, pad int) []byte {
	// walk chunks, insert tEXt before IEND
	var out bytes.Buffer
	out.Write(pngBytes[:8])
	rest := pngBytes[8:]
	for len(rest) >= 8 {
		ln := int(binary.BigEndian.Uint32(rest[:4]))
		typ := string(rest[4:8])
		if typ == "IEND" {
			data := append([]byte("Comment\x00"), bytes.Repeat([]byte("x"), pad)...)
			var hdr [8]byte
			binary.BigEndian.PutUint32(hdr[:4], uint32(len(data)))
			copy(hdr[4:], "tEXt")
			crc := crc32.NewIEEE()
			crc.Write(hdr[4:])
			crc.Write(data)
			out.Write(hdr[:])
			out.Write(data)
			var c [4]byte
			binary.BigEndian.PutUint32(c[:], crc.Sum32())
			out.Write(c[:])
		}
		out.Write(rest[:12+ln])
		rest = rest[12+ln:]
		if typ == "IEND" {
			break
		}
	}
	return out.Bytes()
}

func flatPNG(size, pad int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Set(x, y, color.RGBA{200, 40, 30, 255})
		}
	}
	var b bytes.Buffer
	must("encode flat", png.Encode(&b, img))
	return insertTextChunk(b.Bytes(), pad)
}

func photoImage(w, h int, noise int, seed int64) *image.RGBA {
	r := rand.New(rand.NewSource(seed))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			n := r.Intn(noise*2+1) - noise
			cr := clamp(int64(x)*255/int64(w) + int64(n))
			cg := clamp(int64(y)*255/int64(h) + int64(n))
			cb := clamp(int64(x+y)*255/int64(w+h) + int64(n))
			img.Set(x, y, color.RGBA{uint8(cr), uint8(cg), uint8(cb), 255})
		}
	}
	return img
}

// noiseImage is full-range per-pixel noise: no 256-colour palette can
// hold it within pngquant's quality band, so real pngquant refuses it
// with exit 99 (the Photographic PNG pipeline) at both speeds.
func noiseImage(w, h int, seed int64) *image.RGBA {
	r := rand.New(rand.NewSource(seed))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(r.Intn(256)), uint8(r.Intn(256)), uint8(r.Intn(256)), 255})
		}
	}
	return img
}

func clamp(v int64) int64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

func packICO(frames []struct {
	w, h    uint8
	payload []byte
}) []byte {
	headerLen := 6 + len(frames)*16
	total := headerLen
	for _, f := range frames {
		total += len(f.payload)
	}
	out := make([]byte, total)
	binary.LittleEndian.PutUint16(out[2:4], 1)
	binary.LittleEndian.PutUint16(out[4:6], uint16(len(frames)))
	off := headerLen
	for i, f := range frames {
		o := 6 + i*16
		out[o] = f.w
		out[o+1] = f.h
		binary.LittleEndian.PutUint16(out[o+4:o+6], 1)
		binary.LittleEndian.PutUint16(out[o+6:o+8], 32)
		binary.LittleEndian.PutUint32(out[o+8:o+12], uint32(len(f.payload)))
		binary.LittleEndian.PutUint32(out[o+12:o+16], uint32(off))
		copy(out[off:], f.payload)
		off += len(f.payload)
	}
	return out
}

func bmpPayload(w int) []byte {
	// BITMAPINFOHEADER + 32bpp BGRA XOR mask (bottom-up) + 1bpp AND mask rows padded to 4 bytes
	h := w
	xorSize := w * h * 4
	andRow := ((w + 31) / 32) * 4
	andSize := andRow * h
	payload := make([]byte, 40+xorSize+andSize)
	binary.LittleEndian.PutUint32(payload[0:4], 40)
	binary.LittleEndian.PutUint32(payload[4:8], uint32(int32(w)))
	binary.LittleEndian.PutUint32(payload[8:12], uint32(int32(h*2)))
	binary.LittleEndian.PutUint16(payload[12:14], 1)
	binary.LittleEndian.PutUint16(payload[14:16], 32)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := 40 + (y*w+x)*4
			payload[i] = uint8(y * 255 / h)
			payload[i+1] = uint8(x * 255 / w)
			payload[i+2] = 128
			payload[i+3] = 255
		}
	}
	return payload
}

func main() {
	dir := "testdata/fixtures"
	must("mkdir", os.MkdirAll(dir, 0o755))
	flat := flatPNG(32, 900)
	must("flat", os.WriteFile(filepath.Join(dir, "flat.png"), flat, 0o644))
	var pb bytes.Buffer
	must("photo png", png.Encode(&pb, noiseImage(64, 64, 1)))
	must("photographic", os.WriteFile(filepath.Join(dir, "photographic.png"), pb.Bytes(), 0o644))
	var jb bytes.Buffer
	must("jpeg", jpeg.Encode(&jb, photoImage(96, 72, 12, 2), &jpeg.Options{Quality: 88}))
	must("photo.jpg", os.WriteFile(filepath.Join(dir, "photo.jpg"), jb.Bytes(), 0o644))
	icoFramePNG := flatPNG(32, 500)
	ico := packICO([]struct {
		w, h    uint8
		payload []byte
	}{{32, 32, icoFramePNG}, {16, 16, bmpPayload(16)}})
	must("multi.ico", os.WriteFile(filepath.Join(dir, "multi.ico"), ico, 0o644))
	for _, n := range []string{"flat.png", "photographic.png", "photo.jpg", "multi.ico"} {
		st, _ := os.Stat(filepath.Join(dir, n))
		println(n, st.Size())
	}
}
