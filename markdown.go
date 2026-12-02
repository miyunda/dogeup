package main

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var (
	// ![alt](dest "title") — group 1 is the destination, optionally in <...>.
	// A bare destination may contain one level of balanced parentheses, e.g. shot(1).png.
	reInlineImage = regexp.MustCompile(`!\[[^\]]*\]\(\s*(<[^>\n]+>|(?:[^()\s]|\([^()\s]*\))+)(?:\s+(?:"[^"\n]*"|'[^'\n]*'))?\s*\)`)
	// <img src="dest"> — group 1 or 2 is the destination.
	reHTMLImage = regexp.MustCompile(`(?i)<img\b[^>]*?\bsrc\s*=\s*(?:"([^"]+)"|'([^']+)')`)
	// [id]: dest — reference definitions; only image files are touched.
	reRefDef = regexp.MustCompile(`(?m)^ {0,3}\[[^\]]+\]:[ \t]*(<[^>\n]+>|\S+)`)
)

type imageRef struct {
	Start, End int    // byte range of the destination in the source
	Dest       string // destination as written
	Path       string // resolved local file path
}

// lineIndent returns the visual indent width (tabs to the next multiple of 4) and the rest of the line.
func lineIndent(line string) (int, string) {
	w := 0
	for i, r := range line {
		switch r {
		case ' ':
			w++
		case '\t':
			w += 4 - w%4
		default:
			return w, line[i:]
		}
	}
	return w, ""
}

// fenceRun returns the fence character and run length if s starts a code fence (CommonMark §4.5).
func fenceRun(s string) (byte, int) {
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return 0, 0
	}
	n := 0
	for n < len(s) && s[n] == s[0] {
		n++
	}
	if n < 3 || (s[0] == '`' && strings.ContainsRune(s[n:], '`')) {
		return 0, 0
	}
	return s[0], n
}

// codeRanges returns byte ranges covered by fenced code blocks, indented code
// blocks and inline code spans. Errs on the side of treating text as code: a
// missed upload is harmless, publishing an example's local file is not.
func codeRanges(src string) [][2]int {
	var ranges, prose [][2]int
	var fenceChar byte
	var fenceLen, blockStart int
	inIndented, prevBlank := false, true
	pos := 0
	for _, line := range strings.SplitAfter(src, "\n") {
		start, end := pos, pos+len(line)
		pos = end
		content := strings.TrimRight(line, "\r\n")
		indent, rest := lineIndent(content)
		blank := strings.TrimSpace(content) == ""

		if fenceChar != 0 {
			// Closing fence: same char, at least as long, nothing but spaces after.
			if c, n := fenceRun(rest); indent <= 3 && c == fenceChar && n >= fenceLen &&
				strings.TrimSpace(rest[n:]) == "" {
				ranges = append(ranges, [2]int{blockStart, end})
				fenceChar = 0
			}
			continue
		}
		if c, n := fenceRun(rest); indent <= 3 && c != 0 {
			fenceChar, fenceLen, blockStart = c, n, start
			inIndented, prevBlank = false, false
			continue
		}
		switch {
		case blank:
			// Blank lines neither start nor end an indented block.
		case indent >= 4 && (prevBlank || inIndented):
			inIndented = true
			ranges = append(ranges, [2]int{start, end})
		default:
			inIndented = false
			prose = append(prose, [2]int{start, end})
		}
		prevBlank = blank
	}
	if fenceChar != 0 {
		ranges = append(ranges, [2]int{blockStart, len(src)})
	}

	// Inline code: a run of N backticks closes at the next run of exactly N.
	for _, p := range prose {
		s := src[p[0]:p[1]]
		for i := 0; i < len(s); {
			if s[i] != '`' {
				i++
				continue
			}
			n := 0
			for i+n < len(s) && s[i+n] == '`' {
				n++
			}
			closeAt := -1
			for j := i + n; j < len(s); {
				if s[j] != '`' {
					j++
					continue
				}
				m := 0
				for j+m < len(s) && s[j+m] == '`' {
					m++
				}
				if m == n {
					closeAt = j + m
					break
				}
				j += m
			}
			if closeAt < 0 {
				i += n
				continue
			}
			ranges = append(ranges, [2]int{p[0] + i, p[0] + closeAt})
			i = closeAt
		}
	}
	return ranges
}

func inRanges(pos int, ranges [][2]int) bool {
	for _, r := range ranges {
		if pos >= r[0] && pos < r[1] {
			return true
		}
	}
	return false
}

func isRemote(dest string) bool {
	d := strings.ToLower(dest)
	return strings.Contains(d, "://") || strings.HasPrefix(d, "//") || strings.HasPrefix(d, "data:") || strings.HasPrefix(d, "#")
}

// findLocalImages lists image destinations in src that point at local image files.
// Missing files are returned with Path == "" so callers can warn.
func findLocalImages(src, mdDir string) []imageRef {
	code := codeRanges(src)
	var refs []imageRef
	addMatch := func(start, end int) {
		if start < 0 || inRanges(start, code) {
			return
		}
		dest := src[start:end]
		raw := strings.TrimSuffix(strings.TrimPrefix(dest, "<"), ">")
		if isRemote(raw) || !isImagePath(raw) {
			return
		}
		p := raw
		if u, err := url.PathUnescape(raw); err == nil {
			p = u
		}
		p = expandHome(p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(mdDir, p)
		}
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			p = ""
		}
		refs = append(refs, imageRef{Start: start, End: end, Dest: dest, Path: p})
	}

	for _, m := range reInlineImage.FindAllStringSubmatchIndex(src, -1) {
		addMatch(m[2], m[3])
	}
	for _, m := range reHTMLImage.FindAllStringSubmatchIndex(src, -1) {
		if m[2] >= 0 {
			addMatch(m[2], m[3])
		} else {
			addMatch(m[4], m[5])
		}
	}
	for _, m := range reRefDef.FindAllStringSubmatchIndex(src, -1) {
		addMatch(m[2], m[3])
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Start < refs[j].Start })
	return refs
}

// applyReplacements rewrites each ref's destination using newDest (skipping refs absent from it).
func applyReplacements(src string, refs []imageRef, newDest map[string]string) string {
	var b strings.Builder
	last := 0
	for _, r := range refs {
		nd, ok := newDest[r.Path]
		if !ok || r.Path == "" {
			continue
		}
		b.WriteString(src[last:r.Start])
		b.WriteString(nd)
		last = r.End
	}
	b.WriteString(src[last:])
	return b.String()
}

// replaceOutsideCode replaces old with new everywhere except inside code, returning the count.
func replaceOutsideCode(src, old, new string) (string, int) {
	code := codeRanges(src)
	var b strings.Builder
	n, last := 0, 0
	for i := 0; ; {
		j := strings.Index(src[i:], old)
		if j < 0 {
			break
		}
		at := i + j
		if !inRanges(at, code) {
			b.WriteString(src[last:at])
			b.WriteString(new)
			last = at + len(old)
			n++
		}
		i = at + len(old)
	}
	b.WriteString(src[last:])
	return b.String(), n
}

// writeFileAtomic writes via a temp file + rename, optionally keeping a .bak copy.
func writeFileAtomic(path string, data []byte, backup bool) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if backup {
		orig, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path+".bak", orig, st.Mode().Perm()); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dogeup-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), st.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// walkMarkdown calls fn for every .md file under root, skipping hidden directories.
func walkMarkdown(root string, fn func(path string) error) error {
	return filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(p), ".md") || strings.EqualFold(filepath.Ext(p), ".markdown") {
			return fn(p)
		}
		return nil
	})
}
