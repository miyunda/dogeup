# dogeup design

Usage is in the [README](../README.md). This document records implementation decisions, the DogeCloud API details they rely on, and open items.

## 1. Goals and non-goals

**Goals**
- Single / multiple images: compress → upload → print Markdown links (and copy to clipboard)
- Whole Markdown post: upload local images and rewrite links in place
- Delete / replace uploaded images and purge the CDN cache
- Minimise storage and CDN traffic (both are billed)

**Non-goals (for now)**
- Typora / Obsidian / Zed plugins (Zed calls the CLI via `tasks.json`)
- Uploading straight from the clipboard (see §12)
- Orphan cleanup, a local database

## 2. Code layout

| File | Responsibility |
|---|---|
| `main.go` | CLI: upload / Markdown mode, `rm`, `replace` |
| `config.go` | Config file + env overrides, URL ↔ key mapping |
| `dogecloud.go` | API signing, temporary credentials (cached), CDN refresh |
| `storage.go` | S3 client: list-by-hash, head, put, delete |
| `compress.go` | Decode, EXIF orientation, resize, WebP/JPEG encode, pick smallest |
| `upload.go` | Hash → dedup → compress → put; upload log |
| `markdown.go` | Find local image references (skipping code), rewrite, atomic write |

## 3. Dependencies

| Purpose | Choice | Why |
|---|---|---|
| WebP encode/decode | `github.com/chai2010/webp` | Go's stdlib cannot encode WebP; this embeds libwebp via cgo, so no runtime dependency |
| HEIC decode | `github.com/gen2brain/heic` | libheif + libde265 compiled to WASM and run by wazero: no cgo, works on every release target. Uses a system libheif via purego if one is installed (never in the static Linux build). ~0.8 s for 16 MP, +4 MB binary |
| EXIF orientation | `github.com/rwcarlsen/goexif` | read-only, Orientation tag |
| Resize | `golang.org/x/image/draw` (CatmullRom) | |
| S3 | `aws-sdk-go-v2` | DogeCloud's docs use v1, which is end-of-life |
| Config | `github.com/BurntSushi/toml` | |
| CLI | stdlib `flag` | three commands don't justify more |
| Clipboard | macOS `pbcopy` | |

## 4. DogeCloud API (checked against official docs 2026-11-08, verified live 2026-12-02)

### 4.1 Request signing
Source: <https://docs.dogecloud.com/oss/api-access-token>

- Base URL `https://api.dogecloud.com`
- `signStr = REQUEST_URI + "\n" + body` (URI includes the query string; empty body → empty string)
- `sign = hex(HMAC-SHA1(key=SecretKey, msg=signStr))`
- Header `Authorization: TOKEN <AccessKey>:<sign>`
- The signed body must be byte-identical to what is sent.

The documented test vector (`/auth/upload.json?filename=a.mp4` → `bf5ec167…beadf`) is a unit test.

### 4.2 Temporary S3 credentials
Source: <https://docs.dogecloud.com/oss/api-tmp-token>

`POST /auth/tmp_token.json`, JSON body, 80 000 calls/day.

```json
{"channel": "OSS_FULL", "scopes": ["<bucket>:<prefix>*"], "ttl": 7200}
```

- `OSS_FULL` because we need list, head and delete, not only upload. Scoped to our bucket and prefix (least privilege).
- The docs' HTTP examples say `scope`, the parameter table and Go SDK say `scopes`. **`scopes` works** (verified live).
- Response `data`: `Credentials.{accessKeyId, secretAccessKey, sessionToken}`, `ExpiredAt`, `Buckets[].{name, s3Bucket, s3Endpoint}`. We pick the entry whose `name` equals `config.bucket`.
- Cached in `~/.cache/dogeup/token.json` (mode 600) together with the scope and an owner fingerprint (truncated SHA-256 of the AccessKey, never the key itself); reused only when scope and owner match and more than 5 minutes remain.

### 4.3 S3
Source: <https://docs.dogecloud.com/oss/sdk-full-go>

- `Region = "automatic"`, `BaseEndpoint = s3Endpoint`, `Bucket = s3Bucket` (the provider's bucket name, not the console name).
- Virtual-hosted style works; no `UsePathStyle` needed (verified live; backend is Tencent COS).
- Checksum calculation/validation set to `WhenRequired`, because recent SDK versions add CRC headers that S3-compatible backends may reject.
- Operations: `ListObjectsV2` (find by hash), `HeadObject`, `PutObject`, `DeleteObject`.

### 4.4 CDN refresh
Source: <https://docs.dogecloud.com/cdn/api-refresh-add>

`POST /cdn/refresh/add.json`, form body `rtype=url&urls=<JSON array>`, 30 000 calls/day. We print the returned `task_id` and do not poll.

### 4.5 Server-side image processing (not used)
DogeCloud can transform images by appending a style name to the URL, but only on **standard** buckets, and the original is still what is stored. Local compression saves storage and traffic.

## 5. Compression pipeline

```
read → type?
  SVG / AVIF ──────────────────────────────→ upload as-is (AVIF: warn, metadata kept)
  animated GIF ────────────────────────────→ upload as-is
  JPEG / PNG / WebP / single-frame GIF / HEIC
     → apply EXIF orientation (JPEG)
     → downscale if wider than max_width
     → candidates:
         lossy WebP (quality)            — always
         lossless WebP                   — PNG/GIF sources (keeps screenshot text sharp)
         re-encoded JPEG q90             — JPEG sources
     → pick the smallest candidate
     → PNG/GIF/WebP source and original still smaller? → upload original
```

- Re-encoding drops all metadata including GPS. JPEG and HEIC originals are **never** uploaded as-is, because they are the ones most likely to carry location data (and browsers cannot show HEIC).
- AVIF has no usable Go codec, so it is passed through with a warning that EXIF/GPS is kept. (Possible fix: convert via macOS `sips` first.)
- `Content-Type` follows the output; `Cache-Control: public, max-age=31536000, immutable`.
- HEIF is detected from the `ftyp` major **and compatible** brands (`heic`, `heix`, `hevc`, …) and decoded explicitly: `image.Decode`'s sniffing only knows some major brands and misses files whose major brand is the generic `mif1`. `mif1`/`miaf` alone are not enough because AVIF uses them too.
- HEIC orientation comes from the `irot`/`imir` properties, which libheif applies. The EXIF Orientation tag is deliberately not applied: HEIF makes the transformative properties authoritative, and applying both would double-rotate files that carry both (iPhone writes `irot`).
- `--raw` skips this pipeline entirely and stores the object under a separate stem (§6).

## 6. Object naming

```
key = prefix + hex(sha256(original bytes))[:16] + ["-raw" if --raw] + output extension
e.g. blog/3fa9c2e1b7d04e55.webp, blog/3fa9c2e1b7d04e55-raw.jpg
```

- Raw uploads have their own stem, so a normal upload of the same original never dedups onto an unstripped raw object, and vice versa.

- Hashing the **original** (not the output) means the original alone locates the object (`dogeup rm original.png`), and the key does not depend on encoder version or settings.
- Because the extension depends on compression, lookup is `ListObjectsV2` with prefix `<prefix><stem>.`, done before compressing so duplicates skip all work. If several objects match, the newest wins.
- Trade-off: changing `quality`/`max_width` does not re-process existing uploads. `--force` re-uploads: same key → overwrite and purge the CDN; different extension → upload the new key and **keep** the old one (posts may still link it), printing the `dogeup replace` command that migrates and deletes it.
- 64 bits of hash; collisions are negligible at blog scale.
- Metadata `x-amz-meta-src` stores the URL-escaped original file name as a fallback clue.

## 7. Markdown mode

- Patterns: `![alt](dest "title")`, `![alt](<dest>)`, `<img src="dest">` / `src='dest'`, reference definitions `[id]: dest`.
- Only destinations with an image extension that are not remote (`://`, `//`, `data:`, `#`) are considered. Reference definitions for non-images are untouched.
- Code is excluded, following CommonMark: fenced blocks (a closing fence must use the same character and be at least as long as the opener; unclosed fences run to EOF), indented blocks (≥4 columns after a blank line, tabs expanded to 4) and inline code spans (matching backtick runs). This errs towards treating text as code, e.g. a 4-space-indented list continuation after a blank line: a missed upload is harmless, publishing an example's local file is not.
- Bare destinations may contain one level of balanced parentheses (`shot(1).png`); destinations with spaces must use `<…>`, as CommonMark requires.
- Destinations are URL-unescaped (`%20`), `~` is expanded, relative paths resolve against the Markdown file's directory.
- Each file is uploaded once even if referenced several times.
- Output: `.bak` copy (unless `--no-backup`), then temp file + rename, preserving permissions.
- `--dry-run` does not touch the network.
- A missing file or failed upload leaves that link unchanged and makes the exit code non-zero.

## 8. Upload log

`~/.config/dogeup/uploads.jsonl`, append-only, best effort:

```json
{"time":"2026-12-02T15:47:08+08:00","src":"/abs/path/shot.png","md":"posts/foo.md","key":"blog/12d4a28f1bd50606.webp","url":"https://…/blog/12d4a28f1bd50606.webp","orig_size":86027,"size":38634}
{"time":"2026-12-02T15:47:09+08:00","url":"https://…/blog/12d4a28f1bd50606.webp","deleted":"blog/12d4a28f1bd50606.webp"}
```

Nothing depends on it; it only helps answer "where did this image come from".

## 9. Delete and replace

**`dogeup rm <url | original>...`**
1. Resolve the key(s): a URL must be on `domain` and under `prefix` (guards against deleting anything else); a local file is hashed and both its processed and raw objects are looked up.
2. `DeleteObject` (if it exists; otherwise warn and still purge).
3. CDN refresh for the URL.
4. List `.md` files under `md_root` / `--in` that still reference it (`file:line`).

**`dogeup replace <old-url> <new-image>`**
1. Require a posts directory (`--in` or `md_root`); refuse before uploading otherwise, since deleting is only safe once references are rewritten.
2. Upload the new image. Refuse if it maps to the same key.
3. Rewrite the old URL outside code in every `.md` under the directory (`.bak` kept). Any read/write/walk error aborts and keeps the old object.
4. Delete the old object, purge the CDN, and list remaining mentions (e.g. inside code).

## 10. Errors and security

- Warn if `config.toml` is readable by group/others.
- Secrets and session tokens are never printed.
- DogeCloud API calls retry up to 3 times on network errors / 5xx with exponential backoff. S3 calls rely on the SDK's retryer.
- Batch operations continue after individual failures and exit non-zero at the end.

## 11. Releases

Pushing a `v*` tag runs `.github/workflows/release.yml`:

- cgo (libwebp) means no single runner can cross-compile everything, so each target builds on a matching runner: `macos-latest` builds darwin/arm64 natively and darwin/amd64 with `CC="clang -arch x86_64"`; Linux builds on `ubuntu-24.04` and `ubuntu-24.04-arm` inside a `golang:<go.mod version>-alpine` container as a fully static musl binary, so it runs on any distribution regardless of glibc version (checked on Ubuntu 18.04 / glibc 2.27). `MACOSX_DEPLOYMENT_TARGET=12.0`, the oldest macOS Go supports.
- `-X main.version=<tag>` sets `dogeup version`; `go install` builds fall back to the module version from build info.
- Assets are versionless (`dogeup_<os>_<arch>.tar.gz` + `checksums.txt`) so `install.sh` can use `releases/latest/download/…` without calling the API. Tags containing `-` are published as pre-releases.
- Binaries are not notarised. `curl` does not set the quarantine attribute, so the install script works without Gatekeeper prompts; browser downloads need `xattr -d com.apple.quarantine`.
- Windows is not built: the clipboard uses `pbcopy`, and cgo on Windows needs a MinGW toolchain.

## 12. Possible follow-ups

- `--clip`: upload an image straight from the clipboard (export PNG via `osascript`)
- AVIF output
- Homebrew tap (`brew install miyunda/tap/dogeup`), notarised macOS binaries
- Orphan cleanup: list bucket objects, diff against references under `md_root`, confirm, delete
