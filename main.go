// Command dogeup compresses blog images to WebP and uploads them to DogeCloud OSS.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
)

// version is set by release builds via -ldflags "-X main.version=v0.1.0".
var version = ""

func versionString() string {
	if version != "" {
		return version
	}
	// go install github.com/miyunda/dogeup@vX.Y.Z records the module version.
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

const usage = `dogeup - compress blog images to WebP and upload them to DogeCloud

Usage:
  dogeup [flags] <image|post.md>...       upload images / rewrite local images in Markdown
  dogeup rm [--in dir] <url|image>...      delete uploaded images and purge CDN cache
  dogeup replace [--in dir] <old-url> <new-image>
                                          upload new image, rewrite references, delete old one
  dogeup version                          print the version

Flags:
`

func warnf(format string, a ...any) { fmt.Fprintf(os.Stderr, "warning: "+format+"\n", a...) }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// parseInterspersed lets flags appear before or after positional arguments.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "rm":
			return runRm(args[1:])
		case "replace":
			return runReplace(args[1:])
		case "version", "--version", "-version", "-v":
			fmt.Println("dogeup", versionString())
			return nil
		}
	}

	fs := flag.NewFlagSet("dogeup", flag.ContinueOnError)
	raw := fs.Bool("raw", false, "upload without compression")
	force := fs.Bool("force", false, "re-compress and overwrite even if already uploaded")
	urlOnly := fs.Bool("url", false, "print bare URLs instead of Markdown")
	noCopy := fs.Bool("no-copy", false, "do not copy output to the clipboard")
	dryRun := fs.Bool("dry-run", false, "Markdown mode: list images that would be uploaded, change nothing")
	noBackup := fs.Bool("no-backup", false, "Markdown mode: do not keep a .bak copy")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage); fs.PrintDefaults() }

	files, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if len(files) == 0 {
		fs.Usage()
		return errors.New("no input files")
	}

	cfg, err := loadConfig()
	if err != nil {
		return err
	}

	var up *Uploader
	getUploader := func() (*Uploader, error) {
		if up == nil {
			if up, err = newUploader(cfg); err != nil {
				return nil, err
			}
			up.Force, up.Raw = *force, *raw
		}
		return up, nil
	}

	failed := 0
	var lines []string
	for _, f := range files {
		if isMarkdown(f) {
			failed += processMarkdown(f, getUploader, *dryRun, !*noBackup)
			continue
		}
		u, err := getUploader()
		if err != nil {
			return err
		}
		r, err := u.Upload(f, "")
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s  FAILED: %v\n", f, err)
			failed++
			continue
		}
		fmt.Fprintf(os.Stderr, "%s  %s\n", f, r.Summary())
		line := r.URL
		if !*urlOnly {
			alt := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
			line = fmt.Sprintf("![%s](%s)", alt, r.URL)
		}
		fmt.Println(line)
		lines = append(lines, line)
	}

	if len(lines) > 0 && !*noCopy {
		if err := copyToClipboard(strings.Join(lines, "\n")); err == nil {
			fmt.Fprintln(os.Stderr, "(copied to clipboard)")
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d item(s) failed", failed)
	}
	return nil
}

func isMarkdown(p string) bool {
	ext := strings.ToLower(filepath.Ext(p))
	return ext == ".md" || ext == ".markdown"
}

func processMarkdown(mdPath string, getUploader func() (*Uploader, error), dryRun, backup bool) (failed int) {
	src, err := os.ReadFile(mdPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s  FAILED: %v\n", mdPath, err)
		return 1
	}
	refs := findLocalImages(string(src), filepath.Dir(mdPath))
	fmt.Fprintf(os.Stderr, "%s: %d local image reference(s)\n", mdPath, len(refs))

	newDest := map[string]string{}
	var uploaded, skipped, origTotal, newTotal int
	for _, r := range refs {
		if r.Path == "" {
			warnf("%s: image not found: %s", mdPath, r.Dest)
			failed++
			continue
		}
		if _, done := newDest[r.Path]; done {
			continue
		}
		if dryRun {
			fmt.Fprintf(os.Stderr, "  %s  would upload\n", r.Dest)
			newDest[r.Path] = ""
			continue
		}
		u, err := getUploader()
		if err != nil {
			fmt.Fprintf(os.Stderr, "  FAILED: %v\n", err)
			return failed + 1
		}
		res, err := u.Upload(r.Path, mdPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "  %s  FAILED: %v\n", r.Dest, err)
			failed++
			continue
		}
		fmt.Fprintf(os.Stderr, "  %s  %s\n", r.Dest, res.Summary())
		newDest[r.Path] = res.URL
		if res.Skipped {
			skipped++
		} else {
			uploaded++
			origTotal += res.OrigSize
			newTotal += res.Size
		}
	}
	if dryRun || len(newDest) == 0 {
		return failed
	}

	out := applyReplacements(string(src), refs, newDest)
	if out != string(src) {
		if err := writeFileAtomic(mdPath, []byte(out), backup); err != nil {
			fmt.Fprintf(os.Stderr, "%s  FAILED to write: %v\n", mdPath, err)
			return failed + 1
		}
	}
	fmt.Fprintf(os.Stderr, "%s: uploaded %d (%s → %s), already uploaded %d, failed %d\n",
		mdPath, uploaded, humanSize(origTotal), humanSize(newTotal), skipped, failed)
	return failed
}

// resolveKeys turns a URL on our domain, or a local original image, into object keys.
// An original may have both a processed and a --raw upload; both are returned.
func resolveKeys(cfg *Config, store *Storage, arg string) ([]string, error) {
	if strings.HasPrefix(arg, "http://") || strings.HasPrefix(arg, "https://") {
		key, ok := cfg.KeyFromURL(arg)
		if !ok {
			return nil, fmt.Errorf("%s is not under %s/%s", arg, cfg.Domain, cfg.Prefix)
		}
		return []string{key}, nil
	}
	data, err := os.ReadFile(arg)
	if err != nil {
		return nil, err
	}
	hash := contentHash(data)
	var keys []string
	for _, raw := range []bool{false, true} {
		key, err := store.FindByHash(cfg.Prefix, objectStem(hash, raw))
		if err != nil {
			return nil, err
		}
		if key != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s has not been uploaded", arg)
	}
	return keys, nil
}

func deleteAndPurge(cfg *Config, store *Storage, key string) error {
	if ok, err := store.Exists(key); err != nil {
		return err
	} else if !ok {
		warnf("%s does not exist in bucket; purging CDN anyway", key)
	} else if err := store.Delete(key); err != nil {
		return err
	}
	u := cfg.URLFor(key)
	task, err := refreshCDN(cfg, u)
	if err != nil {
		return fmt.Errorf("deleted, but CDN refresh failed: %w", err)
	}
	appendLog(logEntry{Deleted: key, URL: u})
	fmt.Fprintf(os.Stderr, "deleted %s, CDN refresh task %s\n", u, task)
	return nil
}

func runRm(args []string) error {
	fs := flag.NewFlagSet("dogeup rm", flag.ContinueOnError)
	in := fs.String("in", "", "directory of Markdown files to search for remaining references (default: md_root)")
	targets, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(targets) == 0 {
		return errors.New("usage: dogeup rm [--in dir] <url|image>...")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	store, err := newStorage(cfg)
	if err != nil {
		return err
	}
	dir := cfg.MDRoot
	if *in != "" {
		dir = *in
	}

	failed := 0
	for _, t := range targets {
		keys, err := resolveKeys(cfg, store, t)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s  FAILED: %v\n", t, err)
			failed++
			continue
		}
		for _, key := range keys {
			if err := deleteAndPurge(cfg, store, key); err != nil {
				fmt.Fprintf(os.Stderr, "%s  FAILED: %v\n", t, err)
				failed++
				continue
			}
			reportReferences(dir, cfg.URLFor(key))
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d item(s) failed", failed)
	}
	return nil
}

func reportReferences(dir, u string) {
	if dir == "" {
		fmt.Fprintln(os.Stderr, "  (set md_root or pass --in to check which posts still reference it)")
		return
	}
	found := false
	_ = walkMarkdown(dir, func(p string) error {
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1024*1024), 1024*1024)
		for n := 1; sc.Scan(); n++ {
			if strings.Contains(sc.Text(), u) {
				fmt.Fprintf(os.Stderr, "  still referenced: %s:%d\n", p, n)
				found = true
			}
		}
		return nil
	})
	if !found {
		fmt.Fprintf(os.Stderr, "  no references left in %s\n", dir)
	}
}

func runReplace(args []string) error {
	fs := flag.NewFlagSet("dogeup replace", flag.ContinueOnError)
	in := fs.String("in", "", "directory of Markdown files to rewrite (default: md_root)")
	noBackup := fs.Bool("no-backup", false, "do not keep .bak copies")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: dogeup replace [--in dir] <old-url> <new-image>")
	}
	oldURL, newImg := pos[0], pos[1]

	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	oldKey, ok := cfg.KeyFromURL(oldURL)
	if !ok {
		return fmt.Errorf("%s is not under %s/%s", oldURL, cfg.Domain, cfg.Prefix)
	}
	dir := cfg.MDRoot
	if *in != "" {
		dir = *in
	}
	// Deleting the old object is only safe once every reference has been rewritten.
	if dir == "" {
		return errors.New("replace needs the posts directory: set md_root or pass --in <dir>")
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("--in %s: not a directory", dir)
	}

	up, err := newUploader(cfg)
	if err != nil {
		return err
	}
	res, err := up.Upload(newImg, "")
	if err != nil {
		return err
	}
	if res.Key == oldKey {
		return errors.New("new image is identical to the old one")
	}
	fmt.Fprintf(os.Stderr, "%s  %s\n%s\n", newImg, res.Summary(), res.URL)

	err = walkMarkdown(dir, func(p string) error {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		src := string(b)
		if !strings.Contains(src, oldURL) {
			return nil
		}
		out, n := replaceOutsideCode(src, oldURL, res.URL)
		if n == 0 {
			fmt.Fprintf(os.Stderr, "  %s mentions the old URL only inside code; left unchanged\n", p)
			return nil
		}
		if err := writeFileAtomic(p, []byte(out), !*noBackup); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		fmt.Fprintf(os.Stderr, "  rewrote %s (%d)\n", p, n)
		return nil
	})
	if err != nil {
		return fmt.Errorf("rewrite failed, old image kept (new image is at %s): %w", res.URL, err)
	}
	if err := deleteAndPurge(cfg, up.store, oldKey); err != nil {
		return err
	}
	reportReferences(dir, oldURL)
	return nil
}

func copyToClipboard(s string) error {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(s)
	return cmd.Run()
}
