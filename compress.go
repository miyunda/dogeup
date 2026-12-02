package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	_ "image/png"
	"path/filepath"
	"strings"

	"github.com/chai2010/webp"
	"github.com/gen2brain/heic" // libheif as WASM, no cgo
	"github.com/rwcarlsen/goexif/exif"
	xdraw "golang.org/x/image/draw"
)

type Compressed struct {
	Data        []byte
	Ext         string // with leading dot
	ContentType string
	Note        string // what happened, for the progress line
}

var contentTypes = map[string]string{
	".webp": "image/webp", ".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".png": "image/png", ".gif": "image/gif", ".svg": "image/svg+xml",
	".avif": "image/avif", ".ico": "image/x-icon",
	".heic": "image/heic", ".heif": "image/heif",
}

var imageExts = map[string]bool{
	".webp": true, ".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".svg": true, ".avif": true,
	".heic": true, ".heif": true,
}

func isImagePath(p string) bool { return imageExts[strings.ToLower(filepath.Ext(p))] }

// heifBrands are the ftyp brands of HEVC-coded HEIF. The generic mif1/miaf brands are
// not enough on their own because AVIF uses them too.
var heifBrands = map[string]bool{
	"heic": true, "heix": true, "heim": true, "heis": true,
	"hevc": true, "hevx": true, "hevm": true, "hevs": true,
}

// isHEIF checks the major and compatible brands. image.Decode's sniffing only knows a
// few major brands and misses files whose major brand is mif1.
func isHEIF(data []byte) bool {
	if len(data) < 16 || string(data[4:8]) != "ftyp" {
		return false
	}
	end := min(int(binary.BigEndian.Uint32(data)), len(data))
	if heifBrands[string(data[8:12])] {
		return true
	}
	for i := 16; i+4 <= end; i += 4 {
		if heifBrands[string(data[i:i+4])] {
			return true
		}
	}
	return false
}

func passthrough(data []byte, ext, note string) *Compressed {
	ext = strings.ToLower(ext)
	if ext == ".jpeg" {
		ext = ".jpg"
	}
	ct := contentTypes[ext]
	if ct == "" {
		ct = "application/octet-stream"
	}
	return &Compressed{Data: data, Ext: ext, ContentType: ct, Note: note}
}

func compress(data []byte, name string, quality, maxWidth int) (*Compressed, error) {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".svg" {
		return passthrough(data, ext, "as-is"), nil
	}
	if ext == ".avif" {
		// No usable AVIF codec in Go; the caller warns that metadata is kept.
		return passthrough(data, ext, "as-is, metadata kept"), nil
	}

	var img image.Image
	var err error
	format := "heic"
	if isHEIF(data) {
		// libheif applies irot/imir; HEIF ignores the EXIF orientation tag by design.
		if img, err = heic.Decode(bytes.NewReader(data)); err != nil {
			return nil, fmt.Errorf("decode %s: %w", name, err)
		}
	} else {
		if _, format, err = image.DecodeConfig(bytes.NewReader(data)); err != nil {
			return nil, fmt.Errorf("unsupported image %s: %w", name, err)
		}
		if format == "gif" {
			if g, err := gif.DecodeAll(bytes.NewReader(data)); err == nil && len(g.Image) > 1 {
				return passthrough(data, ".gif", "animated gif, as-is"), nil
			}
		}
		if img, _, err = image.Decode(bytes.NewReader(data)); err != nil {
			return nil, fmt.Errorf("decode %s: %w", name, err)
		}
	}
	if format == "jpeg" {
		img = applyOrientation(img, jpegOrientation(data))
	}
	img = limitWidth(img, maxWidth)

	var candidates []*Compressed
	add := func(b []byte, ext, note string) {
		candidates = append(candidates, &Compressed{Data: b, Ext: ext, ContentType: contentTypes[ext], Note: note})
	}

	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, &webp.Options{Quality: float32(quality)}); err != nil {
		return nil, fmt.Errorf("webp encode %s: %w", name, err)
	}
	add(buf.Bytes(), ".webp", "webp")

	if format == "png" || format == "gif" {
		// Lossy WebP can blur text in screenshots; lossless often wins for flat graphics.
		var lb bytes.Buffer
		if err := webp.Encode(&lb, img, &webp.Options{Lossless: true}); err == nil {
			add(lb.Bytes(), ".webp", "webp lossless")
		}
	}
	if format == "jpeg" {
		// Re-encoded JPEG as a fallback that still strips EXIF/GPS.
		var jb bytes.Buffer
		if err := jpeg.Encode(&jb, img, &jpeg.Options{Quality: 90}); err == nil {
			add(jb.Bytes(), ".jpg", "jpeg re-encoded")
		}
	}

	best := candidates[0]
	for _, c := range candidates[1:] {
		if len(c.Data) < len(best.Data) {
			best = c
		}
	}
	// PNG/GIF/WebP originals rarely carry location data, so keep them if nothing beats them.
	// JPEG and HEIC (camera formats; browsers can't show HEIC) are always re-encoded.
	if origExt, ok := map[string]string{"png": ".png", "gif": ".gif", "webp": ".webp"}[format]; ok && len(best.Data) >= len(data) {
		return passthrough(data, origExt, "original is smaller, as-is"), nil
	}
	return best, nil
}

func jpegOrientation(data []byte) int {
	x, err := exif.Decode(bytes.NewReader(data))
	if err != nil {
		return 1
	}
	tag, err := x.Get(exif.Orientation)
	if err != nil {
		return 1
	}
	o, err := tag.Int(0)
	if err != nil {
		return 1
	}
	return o
}

// applyOrientation maps EXIF orientation 1–8 to an upright image.
func applyOrientation(src image.Image, o int) image.Image {
	if o < 2 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

func limitWidth(src image.Image, maxWidth int) image.Image {
	b := src.Bounds()
	if maxWidth <= 0 || b.Dx() <= maxWidth {
		return src
	}
	h := b.Dy() * maxWidth / b.Dx()
	if h < 1 {
		h = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, maxWidth, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	return dst
}
