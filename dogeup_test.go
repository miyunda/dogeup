package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestCodeBlocksAreSkipped(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.png"), []byte("x"), 0o644)
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"four-backtick fence containing ```", "````md\n```\n![x](a.png)\n```\n````\n![y](a.png)\n", 1},
		{"tilde fence", "~~~\n![x](a.png)\n~~~\n", 0},
		{"unclosed fence runs to EOF", "```\n![x](a.png)\n", 0},
		{"short closer does not close", "````\n![x](a.png)\n```\n![y](a.png)\n", 0},
		{"indented code after blank line", "text\n\n    ![x](a.png)\n\n    ![y](a.png)\n", 0},
		{"tab-indented code", "\n\t![x](a.png)\n", 0},
		{"indented lazy continuation is prose", "para\n    ![x](a.png)\n", 1},
		{"backtick info string with backtick is not a fence", "``` a`b\n![x](a.png)\n", 1},
		{"inline code", "see `![x](a.png)` and ![y](a.png)\n", 1},
	}
	for _, tc := range cases {
		if got := len(findLocalImages(tc.src, dir)); got != tc.want {
			t.Errorf("%s: got %d refs, want %d", tc.name, got, tc.want)
		}
	}
}

func TestBalancedParensInDestination(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "shot(1).png"), []byte("x"), 0o644)
	refs := findLocalImages(`![s](shot(1).png "t") and ![s](shot(1).png)`, dir)
	if len(refs) != 2 || refs[0].Dest != "shot(1).png" || refs[0].Path == "" {
		t.Fatalf("refs = %+v", refs)
	}
}

func TestReplaceOutsideCode(t *testing.T) {
	old, nu := "https://cdn/old.webp", "https://cdn/new.webp"
	src := "![a](" + old + ")\n```\n![b](" + old + ")\n```\n`" + old + "`\n<img src=\"" + old + "\">\n"
	out, n := replaceOutsideCode(src, old, nu)
	if n != 2 {
		t.Fatalf("n = %d, want 2\n%s", n, out)
	}
	if strings.Count(out, old) != 2 || strings.Count(out, nu) != 2 {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func TestObjectStemSeparatesRaw(t *testing.T) {
	if objectStem("abc", false) != "abc" || objectStem("abc", true) != "abc-raw" {
		t.Fatal("unexpected stems")
	}
	// FindByHash lists prefix+stem+".", so a processed lookup can never match a raw key.
	if strings.HasPrefix("blog/abc-raw.jpg", "blog/"+objectStem("abc", false)+".") {
		t.Fatal("processed lookup would match raw object")
	}
}

func TestTokenCacheIsPerAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	scope := "bucket:blog/*"
	tok := tmpToken{ExpiredAt: time.Now().Add(time.Hour).Unix(), Scope: scope, Owner: keyFingerprint("AK_A")}
	b, _ := json.Marshal(tok)
	os.WriteFile(path, b, 0o600)

	if loadCachedToken(path, scope, keyFingerprint("AK_A")) == nil {
		t.Fatal("same account should hit the cache")
	}
	if loadCachedToken(path, scope, keyFingerprint("AK_B")) != nil {
		t.Fatal("different account must not reuse the cached token")
	}
	if loadCachedToken(path, "bucket:other/*", keyFingerprint("AK_A")) != nil {
		t.Fatal("different scope must not reuse the cached token")
	}
	if strings.Contains(string(b), "AK_A") {
		t.Fatal("cache must not contain the AccessKey")
	}

	tok.ExpiredAt = time.Now().Add(time.Minute).Unix()
	b, _ = json.Marshal(tok)
	os.WriteFile(path, b, 0o600)
	if loadCachedToken(path, scope, keyFingerprint("AK_A")) != nil {
		t.Fatal("token expiring within 5 minutes must not be reused")
	}
}

func TestCompressHEIC(t *testing.T) {
	if !isImagePath("IMG_0001.HEIC") {
		t.Fatal(".HEIC should be treated as an image")
	}
	// Both fixtures store 64x32 pixels with irot = 90° anticlockwise, so the upright
	// image is 32x64. mif1.heic has major brand mif1 (heic only in compatible brands).
	for _, name := range []string{"irot90.heic", "mif1.heic"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			c, err := compress(data, name, 80, 2000)
			if err != nil {
				t.Fatal(err)
			}
			if c.Ext != ".webp" || c.ContentType != "image/webp" {
				t.Fatalf("got %s %s, want .webp", c.Ext, c.ContentType)
			}
			cfg, _, err := image.DecodeConfig(bytes.NewReader(c.Data))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Width != 32 || cfg.Height != 64 {
				t.Fatalf("size %dx%d, want 32x64 (irot not applied?)", cfg.Width, cfg.Height)
			}
		})
	}
}

func TestIsHEIF(t *testing.T) {
	ftyp := func(major string, compat ...string) []byte {
		b := []byte{0, 0, 0, byte(16 + 4*len(compat)), 'f', 't', 'y', 'p'}
		b = append(b, major...)
		b = append(b, 0, 0, 0, 0)
		for _, c := range compat {
			b = append(b, c...)
		}
		return b
	}
	cases := []struct {
		data []byte
		want bool
	}{
		{ftyp("heic", "mif1", "heic"), true},
		{ftyp("mif1", "miaf", "heic"), true},
		{ftyp("avif", "mif1", "miaf"), false},
		{ftyp("mif1", "avif"), false},
		{[]byte("\x89PNG\r\n\x1a\n........"), false},
	}
	for i, c := range cases {
		if got := isHEIF(c.data); got != c.want {
			t.Errorf("case %d: isHEIF = %v, want %v", i, got, c.want)
		}
	}
}
