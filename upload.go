package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type Uploader struct {
	cfg   *Config
	store *Storage
	Force bool
	Raw   bool
}

type UploadResult struct {
	URL      string
	Key      string
	OrigSize int
	Size     int
	Skipped  bool // already existed
	Note     string
}

func newUploader(cfg *Config) (*Uploader, error) {
	s, err := newStorage(cfg)
	if err != nil {
		return nil, err
	}
	return &Uploader{cfg: cfg, store: s}, nil
}

// objectStem is the key without prefix and extension. Raw uploads get their own stem
// so a later normal upload never dedups onto an unstripped original (and vice versa).
func objectStem(hash string, raw bool) string {
	if raw {
		return hash + "-raw"
	}
	return hash
}

func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

func (u *Uploader) Upload(path, mdPath string) (*UploadResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	stem := objectStem(contentHash(data), u.Raw)
	existing, err := u.store.FindByHash(u.cfg.Prefix, stem)
	if err != nil {
		return nil, err
	}
	if existing != "" && !u.Force {
		return &UploadResult{URL: u.cfg.URLFor(existing), Key: existing, OrigSize: len(data), Skipped: true, Note: "exists"}, nil
	}

	var c *Compressed
	if u.Raw {
		c = passthrough(data, filepath.Ext(path), "raw")
	} else if c, err = compress(data, path, u.cfg.Quality, u.cfg.MaxWidth); err != nil {
		return nil, err
	}
	switch c.Ext {
	case ".avif":
		warnf("%s: AVIF is uploaded as-is; its metadata (EXIF/GPS) is NOT stripped", path)
	case ".heic", ".heif":
		warnf("%s: uploaded raw; most browsers cannot display HEIC and its metadata (EXIF/GPS) is NOT stripped", path)
	}

	key := u.cfg.Prefix + stem + c.Ext
	if err := u.store.Put(key, c.Data, c.ContentType, filepath.Base(path)); err != nil {
		return nil, err
	}

	switch {
	case existing == key:
		// --force overwrote an object the CDN may have cached.
		if _, err := refreshCDN(u.cfg, u.cfg.URLFor(existing)); err != nil {
			warnf("CDN refresh: %v", err)
		}
	case existing != "":
		// The extension changed. Posts may still link the old URL, so never delete it here.
		warnf("old object kept: %s\n  to migrate posts and delete it: dogeup replace %s %s --in <dir>",
			u.cfg.URLFor(existing), u.cfg.URLFor(existing), path)
	}

	abs, _ := filepath.Abs(path)
	appendLog(logEntry{Src: abs, MD: mdPath, Key: key, URL: u.cfg.URLFor(key), OrigSize: len(data), Size: len(c.Data)})
	return &UploadResult{URL: u.cfg.URLFor(key), Key: key, OrigSize: len(data), Size: len(c.Data), Note: c.Note}, nil
}

type logEntry struct {
	Time     string `json:"time"`
	Src      string `json:"src,omitempty"`
	MD       string `json:"md,omitempty"`
	Key      string `json:"key,omitempty"`
	URL      string `json:"url,omitempty"`
	OrigSize int    `json:"orig_size,omitempty"`
	Size     int    `json:"size,omitempty"`
	Deleted  string `json:"deleted,omitempty"`
}

// appendLog is best effort: the log only aids lookup and is never required.
func appendLog(e logEntry) {
	e.Time = time.Now().Format(time.RFC3339)
	b, _ := json.Marshal(e)
	_ = os.MkdirAll(configDir(), 0o700)
	f, err := os.OpenFile(filepath.Join(configDir(), "uploads.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(b, '\n'))
}

func humanSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.2fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%dKB", n>>10)
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func (r *UploadResult) Summary() string {
	if r.Skipped {
		return "already uploaded"
	}
	return fmt.Sprintf("%s → %s (%s)", humanSize(r.OrigSize), humanSize(r.Size), r.Note)
}
