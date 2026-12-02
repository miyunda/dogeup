package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSignMatchesDocVector(t *testing.T) {
	// Test vector from https://docs.dogecloud.com/oss/api-access-token
	got := sign("MY_SECRET_KEY", "/auth/upload.json?filename=a.mp4", nil)
	if want := "bf5ec167c882d6ffa8afa4a1d2c2ed8d622beadf"; got != want {
		t.Fatalf("sign = %s, want %s", got, want)
	}
}

func TestKeyFromURL(t *testing.T) {
	c := &Config{Domain: "https://img.example.com", Prefix: "blog/"}
	cases := []struct {
		in, key string
		ok      bool
	}{
		{"https://img.example.com/blog/abc.webp", "blog/abc.webp", true},
		{"http://img.example.com/blog/abc.webp?x=1", "blog/abc.webp", true},
		{"https://img.example.com/other/abc.webp", "other/abc.webp", false},
		{"https://evil.example.com/blog/abc.webp", "", false},
	}
	for _, tc := range cases {
		key, ok := c.KeyFromURL(tc.in)
		if key != tc.key || ok != tc.ok {
			t.Errorf("KeyFromURL(%q) = %q,%v want %q,%v", tc.in, key, ok, tc.key, tc.ok)
		}
	}
}

func TestFindAndReplaceMarkdown(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a.png", "b c.jpg", "d.gif", "e.png"} {
		os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644)
	}
	src := strings.Join([]string{
		"![a](a.png)",
		`![bc](<b c.jpg> "title")`,
		"![bc2](b%20c.jpg)",
		"![remote](https://x.com/r.png)",
		"`![inline](a.png)`",
		"```",
		"![fenced](a.png)",
		"```",
		`<img alt="d" src="d.gif" width=10>`,
		"![ref][e]",
		"[e]: e.png",
		"[link]: notes.txt",
		"![missing](nope.png)",
	}, "\n")

	refs := findLocalImages(src, dir)
	var dests []string
	for _, r := range refs {
		dests = append(dests, r.Dest)
	}
	want := []string{"a.png", "<b c.jpg>", "b%20c.jpg", "d.gif", "e.png", "nope.png"}
	if strings.Join(dests, "|") != strings.Join(want, "|") {
		t.Fatalf("dests = %v, want %v", dests, want)
	}
	if refs[len(refs)-1].Path != "" {
		t.Fatalf("missing file should have empty Path")
	}

	m := map[string]string{}
	for _, r := range refs {
		if r.Path != "" {
			m[r.Path] = "https://cdn/" + filepath.Base(r.Path)
		}
	}
	out := applyReplacements(src, refs, m)
	for _, s := range []string{
		"![a](https://cdn/a.png)", `![bc](https://cdn/b c.jpg "title")`, "![bc2](https://cdn/b c.jpg)",
		"`![inline](a.png)`", "![fenced](a.png)", `src="https://cdn/d.gif"`, "[e]: https://cdn/e.png",
		"[link]: notes.txt", "![missing](nope.png)", "![remote](https://x.com/r.png)",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output missing %q\n%s", s, out)
		}
	}
}

func TestApplyOrientation(t *testing.T) {
	// 2x1 image: red, blue. Orientation 6 (rotate 90° CW) → 1x2: red on top.
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	src.Set(0, 0, red)
	src.Set(1, 0, blue)
	got := applyOrientation(src, 6)
	if b := got.Bounds(); b.Dx() != 1 || b.Dy() != 2 {
		t.Fatalf("bounds = %v", b)
	}
	if got.At(0, 0) != red || got.At(0, 1) != blue {
		t.Fatalf("pixels wrong after orientation 6")
	}
	got = applyOrientation(src, 8)
	if got.At(0, 0) != blue || got.At(0, 1) != red {
		t.Fatalf("pixels wrong after orientation 8")
	}
}

func TestCompressPNGToWebPAndResize(t *testing.T) {
	// Noise approximates a photo: incompressible for PNG, so lossy WebP must win.
	img := image.NewRGBA(image.Rect(0, 0, 3000, 1000))
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = uint8(rnd.IntN(256))
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)

	c, err := compress(buf.Bytes(), "shot.png", 80, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if c.Ext != ".webp" || c.ContentType != "image/webp" {
		t.Fatalf("got %s %s", c.Ext, c.ContentType)
	}
	if len(c.Data) >= buf.Len() {
		t.Fatalf("not smaller: %d >= %d", len(c.Data), buf.Len())
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(c.Data))
	if err != nil || cfg.Width != 2000 || cfg.Height != 666 {
		t.Fatalf("decoded %v %+v", err, cfg)
	}
}

func TestCompressSVGPassthrough(t *testing.T) {
	c, err := compress([]byte("<svg/>"), "x.svg", 80, 2000)
	if err != nil || c.ContentType != "image/svg+xml" || string(c.Data) != "<svg/>" {
		t.Fatalf("%v %+v", err, c)
	}
}
