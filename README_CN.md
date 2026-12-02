# dogeup

[English](README.md)

把博客配图压缩成 WebP 并上传到[多吉云](https://www.dogecloud.com/)云存储，输出可直接粘贴的 Markdown 图片链接。

- 单个 Go 二进制，无运行时依赖
- 本地转 WebP、限宽，JPEG/PNG/WebP/GIF/HEIC 去除 EXIF（含 GPS），省存储也省 CDN 流量
- iPhone 的 HEIC 照片自动转成 WebP
- 以**原图内容哈希**命名，重复上传自动去重，URL 永久不变
- 整篇 Markdown 模式：把文中本地图片批量上传并原地替换为 CDN 链接
- 删除 / 替换已上传图片，并自动刷新 CDN 缓存

设计细节见 [docs/DESIGN.md](docs/DESIGN.md)（英文）。

## 安装

支持 macOS 12+（Apple Silicon / Intel）和 Linux（amd64 / arm64，静态链接，不挑发行版）：

```bash
curl -fsSL https://raw.githubusercontent.com/miyunda/dogeup/main/install.sh | sh
```

脚本会下载最新的 [Release](https://github.com/miyunda/dogeup/releases)，校验 SHA-256 后把 `dogeup` 安装到 `/usr/local/bin`（该目录需要 sudo 时会提示输入密码）。再运行一次即可升级。可选参数：

```bash
curl -fsSL https://raw.githubusercontent.com/miyunda/dogeup/main/install.sh | DOGEUP_VERSION=v0.1.0 sh              # 指定版本
curl -fsSL https://raw.githubusercontent.com/miyunda/dogeup/main/install.sh | DOGEUP_INSTALL_DIR=~/.local/bin sh    # 不用 sudo
```

安装后运行 `dogeup version` 确认。卸载：删除二进制（`sudo rm /usr/local/bin/dogeup`），需要的话再删 `~/.config/dogeup/`。

如果是用浏览器从 Releases 页面下载的压缩包，macOS 会给它加隔离标记，运行前执行 `xattr -d com.apple.quarantine dogeup`。

### 从源码安装

```bash
go install github.com/miyunda/dogeup@latest
```

需要 Go 和 C 编译器（macOS 上即 Xcode Command Line Tools；WebP 编码通过 cgo 内嵌 libwebp）。二进制位于 `$(go env GOPATH)/bin`（通常是 `~/go/bin`），把它加入 `PATH` 后才能直接用 `dogeup` 运行。

## 配置

`~/.config/dogeup/config.toml`（权限保持 `600`）：

```toml
access_key = "..."                       # 多吉云 用户中心 → 密钥管理
secret_key = "..."
bucket     = "blog-img"                  # 控制台里的存储空间名称（不是 s3Bucket）
domain     = "https://img.example.com"   # 存储空间绑定的 CDN 加速域名
prefix     = "blog/"                     # 对象 key 前缀
quality    = 80                          # WebP 有损质量 1–100
max_width  = 2000                        # 超过此宽度等比缩小；0 表示不限
md_root    = "~/blog/content"            # 可选：rm/replace 搜索引用的目录
```

环境变量 `DOGECLOUD_ACCESS_KEY` / `DOGECLOUD_SECRET_KEY` 优先于配置文件。

> ⚠️ AccessKey/SecretKey 拥有账号完全控制权，切勿提交到 git 或分享。

## 用法

链接输出到 stdout，进度信息输出到 stderr。

### 上传图片

```bash
dogeup shot.png
# shot.png  1.24MB → 186KB (webp)
# ![shot](https://img.example.com/blog/3fa9c2e1b7d04e55.webp)
# (copied to clipboard)

dogeup a.png b.jpg IMG_0001.HEIC       # 多张
dogeup --url shot.png          # 只输出 URL
dogeup --raw shot.png          # 不压缩，原样上传（单独存为 <hash>-raw.<ext>，保留元数据）
dogeup --force shot.png        # 重新压缩并覆盖（如调整了 quality），并刷新 CDN
dogeup --no-copy shot.png      # 不写剪贴板
```

### 整篇 Markdown

```bash
dogeup post.md --dry-run       # 列出将上传的本地图片，不联网、不改文件
dogeup post.md                 # 上传并替换，原文件备份为 post.md.bak
dogeup post.md --no-backup
```

识别 `![alt](path)`、`![alt](<带空格的路径> "title")`、`<img src="path">` 和引用定义 `[id]: path`。远程链接、代码（围栏代码块、缩进代码块、行内代码）中的内容不会改动；不带尖括号的路径可包含配对括号（如 `shot(1).png`），带空格的路径需写成 `<…>`；相对路径按 .md 所在目录解析；找不到的文件会报告并保留原链接。

### 删除

```bash
dogeup rm https://img.example.com/blog/3fa9c2e1b7d04e55.webp
dogeup rm 原图.png             # 由原图计算哈希定位对象
```

删除对象 → 刷新该 URL 的 CDN 缓存 → 列出 `md_root`（或 `--in dir`）下仍引用它的文章。

### 替换

```bash
dogeup replace https://img.example.com/blog/3fa9c2e1b7d04e55.webp 打码后.png --in ~/blog/content
```

必须指定文章目录（`--in` 或 `md_root`）。上传新图 → 把目录下所有 .md 中代码之外的旧 URL 改为新 URL（保留 .bak）→ 删除旧对象并刷新 CDN。任何文件读写失败时保留旧对象。

### 上传日志

每次上传和删除都会追加到 `~/.config/dogeup/uploads.jsonl`：

```bash
grep 截图 ~/.config/dogeup/uploads.jsonl
```

## 在 Zed 中使用

在 `~/.config/zed/tasks.json` 中添加：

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

命令面板 → `task: spawn` 运行。

## 注意事项

- **删除≠消失**：`rm` 会刷新 CDN，但读者浏览器缓存、RSS 阅读器、archive.org 等第三方副本无法撤回。敏感图请尽早处理。
- HEIC 通过内嵌的 libheif WebAssembly 版本解码，比其他格式慢（1200 万像素约 1 秒）。`--raw` 会原样上传 HEIC，大多数浏览器无法显示。
- AVIF 和 SVG 原样上传。AVIF 的元数据（EXIF/GPS）**不会**被去除，上传时会给出警告。
- `--force` 重新处理后扩展名若与之前不同，旧对象会保留（文章可能还在引用），请用 `dogeup replace` 迁移并删除。
- 哈希命名的 URL 不可猜测，未被文章引用的图片外人无法遍历到。
- CDN 域名若还没有有效的 HTTPS 证书，请先配置证书或把 `domain` 写成 `http://…`，否则 HTTPS 博客里图片无法加载。
