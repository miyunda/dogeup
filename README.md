# dogeup

[中文说明](README_CN.md)

Compress blog images to WebP and upload them to [DogeCloud](https://www.dogecloud.com/) object storage, printing ready-to-paste Markdown image links.

- Single Go binary, no runtime dependencies
- Local WebP conversion, width limit, EXIF/GPS stripped from JPEG/PNG/WebP/GIF/HEIC — saves both storage and CDN traffic
- iPhone HEIC photos are converted to WebP automatically
- Objects are named by the **hash of the original file**: re-uploads are deduplicated and URLs never change
- Whole-post mode: upload every local image in a Markdown file and rewrite the links in place
- Delete / replace uploaded images, with automatic CDN cache purge

Design details: [docs/DESIGN.md](docs/DESIGN.md).

## Install

macOS 12+ (Apple Silicon / Intel) and Linux (amd64 / arm64, static binary, any distribution):

```bash
curl -fsSL https://raw.githubusercontent.com/miyunda/dogeup/main/install.sh | sh
```

This downloads the latest [release](https://github.com/miyunda/dogeup/releases), verifies its SHA-256 checksum and installs `dogeup` to `/usr/local/bin` (asking for your password if that directory needs sudo). Run the same command again to upgrade. Options:

```bash
curl -fsSL https://raw.githubusercontent.com/miyunda/dogeup/main/install.sh | DOGEUP_VERSION=v0.1.0 sh              # a specific version
curl -fsSL https://raw.githubusercontent.com/miyunda/dogeup/main/install.sh | DOGEUP_INSTALL_DIR=~/.local/bin sh    # no sudo
```

Check it worked with `dogeup version`. To uninstall, delete the binary (`sudo rm /usr/local/bin/dogeup`) and optionally `~/.config/dogeup/`.

Downloaded the archive from the Releases page in a browser instead? macOS will quarantine it; clear that with `xattr -d com.apple.quarantine dogeup`.

### From source

```bash
go install github.com/miyunda/dogeup@latest
```

Requires Go and a C compiler (Xcode Command Line Tools on macOS; WebP encoding embeds libwebp via cgo). The binary lands in `$(go env GOPATH)/bin` (usually `~/go/bin`); add that to your `PATH` to run it as `dogeup`.

## Configuration

`~/.config/dogeup/config.toml` (keep it `chmod 600`):

```toml
access_key = "..."                       # DogeCloud console → Key management
secret_key = "..."
bucket     = "blog-img"                  # bucket name as shown in the console (not s3Bucket)
domain     = "https://img.example.com"   # CDN domain bound to the bucket
prefix     = "blog/"                     # object key prefix
quality    = 80                          # lossy WebP quality, 1–100
max_width  = 2000                        # downscale wider images; 0 = no limit
md_root    = "~/blog/content"            # optional: where rm/replace look for references
```

`DOGECLOUD_ACCESS_KEY` / `DOGECLOUD_SECRET_KEY` environment variables override the file.

> ⚠️ The AccessKey/SecretKey pair has full control over your account. Never commit or share it.

## Usage

Links go to stdout, progress goes to stderr.

### Upload images

```bash
dogeup shot.png
# shot.png  1.24MB → 186KB (webp)
# ![shot](https://img.example.com/blog/3fa9c2e1b7d04e55.webp)
# (copied to clipboard)

dogeup a.png b.jpg IMG_0001.HEIC  # several at once
dogeup --url shot.png          # bare URL instead of Markdown
dogeup --raw shot.png          # skip compression (stored separately as <hash>-raw.<ext>; metadata kept)
dogeup --force shot.png        # re-compress and overwrite (e.g. after changing quality); purges CDN
dogeup --no-copy shot.png      # don't touch the clipboard
```

### Whole Markdown post

```bash
dogeup post.md --dry-run       # list local images that would be uploaded; no network, no changes
dogeup post.md                 # upload and rewrite; original kept as post.md.bak
dogeup post.md --no-backup
```

Recognised: `![alt](path)`, `![alt](<path with spaces> "title")`, `<img src="path">`, and reference definitions `[id]: path`. Remote links and anything inside code (fenced or indented blocks, inline code) are left alone. Unquoted paths may contain balanced parentheses (`shot(1).png`); paths with spaces need `<…>`. Relative paths resolve against the Markdown file's directory. Missing files are reported and their links left unchanged.

### Delete

```bash
dogeup rm https://img.example.com/blog/3fa9c2e1b7d04e55.webp
dogeup rm original.png         # locate the object by hashing the original file
```

Deletes the object, purges the URL from the CDN, then lists posts under `md_root` (or `--in dir`) that still reference it.

### Replace

```bash
dogeup replace https://img.example.com/blog/3fa9c2e1b7d04e55.webp redacted.png --in ~/blog/content
```

Requires a posts directory (`--in` or `md_root`). Uploads the new image, rewrites the old URL outside code in every `.md` under the directory (with `.bak` copies), then deletes the old object and purges the CDN. If any file cannot be read or written, the old object is kept.

### Upload log

Every upload and deletion is appended to `~/.config/dogeup/uploads.jsonl`:

```bash
grep screenshot ~/.config/dogeup/uploads.jsonl
```

## Using it from Zed

Add to `~/.config/zed/tasks.json`:

```json
[
  {
    "label": "dogeup: upload images in this post",
    "command": "dogeup",
    "args": ["$ZED_FILE"],
    "reveal": "always"
  }
]
```

Run it via the command palette → `task: spawn`.

## Caveats

- **Deleted is not gone.** `rm` purges the CDN, but readers' browser caches, RSS readers and archives (archive.org etc.) may keep copies. Act early on sensitive images.
- HEIC is decoded with an embedded WebAssembly build of libheif, so it is slower than other formats (about 1 s for a 12 MP photo). `--raw` uploads HEIC unchanged, which most browsers cannot display.
- AVIF and SVG are uploaded as-is. AVIF metadata (EXIF/GPS) is **not** stripped; you get a warning.
- If `--force` produces a different extension than before, the old object is kept (posts may still link it). Use `dogeup replace` to migrate and delete it.
- Hash-based URLs are unguessable, so images no post links to cannot be enumerated by outsiders.
- If your CDN domain has no valid HTTPS certificate yet, set `domain` to `http://…` or fix the certificate first, otherwise the images will not load on an HTTPS blog.
