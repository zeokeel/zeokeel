# ZeoKeel 常用命令。Linux 上 Wails 3.1 默认使用 GTK4 + WebKitGTK 6.0；
# 只装了 GTK3 + WebKitGTK 4.1 的机器用默认的 TAGS=gtk3，装了 GTK4 的机器可以 `make TAGS=`。
#
# cgo 策略（HANDOFF D24）：产品代码一律 CGO_ENABLED=0 + `-tags purego`（`make build`）；
# 唯一例外是 Wails 的 GTK/WebKit 构建（`make build-desktop`），它只在发布打包时跑，
# 不进 CI。macOS/Windows 的壳用 purego 交叉编译，签名与公证都在 Linux 上完成。
TAGS ?= gtk3
GO   ?= go
BIN  ?= bin
DIST ?= dist
ARCH ?= amd64
PKG_ID ?= zeokeel

# 图标集（生成物，不入库）：Wails 的窗口/托盘、Linux 图标主题、Windows .ico、macOS .icns
# 都从 logo/*.svg 现渲染，清单见 build/icons/manifest.json。
ICONS          ?= build/icons
ICONS_RENDERER ?= auto

# 版本：发布时 = 当前提交上的 tag（vX.Y.Z）；否则 = version.go 的 ProductVersion 加 -dev。
# 单一事实来源是 apps/desktop/version.go 的 ProductVersion —— CI 校验 tag 与它一致。
PRODUCT_VERSION := $(shell sed -n 's/^const ProductVersion = "\(.*\)"$$/\1/p' apps/desktop/version.go)
TAG_VERSION     := $(shell git describe --tags --exact-match --match 'v[0-9]*' 2>/dev/null | sed 's/^v//')
VERSION         ?= $(or $(TAG_VERSION),$(PRODUCT_VERSION)-dev)
# deb 版本用 ~ 表示预发布（0.1.0-dev → 0.1.0~dev），排序低于正式版。
DEB_VERSION      = $(subst -dev,~dev,$(VERSION))
# Windows 资源要求四段纯数字版本号：0.1.0 → 0.1.0.0（预发布后缀丢弃）。
VERSION_NUMERIC  = $(shell printf '%s' '$(VERSION)' | sed -E 's/[^0-9.].*$$//')
VERSION4         = $(VERSION_NUMERIC).0
# 可复现打包：tar/deb 的时间戳取最后提交时间，除非显式给出 SOURCE_DATE_EPOCH。
SOURCE_DATE_EPOCH ?= $(shell git log -1 --format=%ct 2>/dev/null || echo 0)

# Linux 产物名要与 apps/desktop/update.go 的 assetSuffixes 对齐（deb 认 "linux-amd64.deb"）。
LINUX_TARROOT := $(DIST)/stage/tar/$(PKG_ID)-$(VERSION)-linux-$(ARCH)
LINUX_STAGE   := $(DIST)/stage/deb/$(PKG_ID)_$(DEB_VERSION)_$(ARCH)
LINUX_TARBALL := $(DIST)/$(PKG_ID)-$(VERSION)-linux-$(ARCH).tar.gz
LINUX_DEB     := $(DIST)/$(PKG_ID)-$(VERSION)-linux-$(ARCH).deb
ICON_SIZES    := 16 24 32 48 64 128 256 512

# 交叉编译目标：darwin/windows 的壳走 Wails 的 purego 后端（零 cgo），所以在 Linux 上可直接产出。
CROSS_TARGETS ?= darwin/amd64 darwin/arm64 windows/amd64 windows/arm64
CROSS_DIR     := $(DIST)/cross

.PHONY: all help version frontend build cli build-desktop environment-daemon desktop icons gofmt test race race-hot vet vet-gtk3 \
        parity parity-check docs-targets wire-audit wire-audit-strict capaudit capaudit-warn \
        cross-vet windows-parity verify verify-full privacy \
        e2e-journey e2e-first-run e2e-chat e2e-boot e2e-capabilities e2e-interop \
        e2e-remote-matrix e2e-tool-matrix e2e-desktop ssh-helper \
        package-linux package-cross release-notes clean distclean

## 默认目标：构建浏览器/服务器版（等同 make build）
all: build

## help 与 docs-targets 共用的提取器：说明取目标行尾的 `## 说明`，否则取紧邻其上的 `## 说明`
## 块的首行（两种写法都支持，新增目标时随手写一句即可）。
## 注意两处转义：`$$` 是 recipe 里给 shell 的 `$`；`\#` 是因为变量赋值里的 `#` 会被当成注释。
HELP_AWK = '/^\#\# / { if (!have) { d = substr($$0, 4); have = 1 } next } \
           /^[a-z0-9][a-z0-9_.-]*:/ { \
             line = $$0; t = line; sub(/:.*/, "", t); \
             if (line ~ /\#\# /) { sub(/^[^\#]*\#\# /, "", line); d = line } \
             if (!(t in seen)) { seen[t] = 1; printf "  %-18s %s\n", t, d } \
             d = ""; have = 0; next \
           } \
           { have = 0 }'

## 列出全部目标与一行说明（来源就是本文件，因此永远与实际目标一致）
help: ## 列出全部目标与一行说明
	@awk $(HELP_AWK) $(MAKEFILE_LIST) | LC_ALL=C sort

version: ## 打印发布用版本号及其派生形式
	@echo "VERSION=$(VERSION)"
	@echo "DEB_VERSION=$(DEB_VERSION)"
	@echo "VERSION4=$(VERSION4)"
	@echo "SOURCE_DATE_EPOCH=$(SOURCE_DATE_EPOCH)"

## 前端：从 npm 安装锁定的 DSH 发布产物并收集进 frontend/dist（开发机需要 Node）
frontend:
	cd frontend && npm ci --ignore-scripts --no-audit --no-fund
	$(GO) run ./tools/dshfrontend

## 浏览器/服务器版 zeokeel（纯 Go，零 cgo，前端已内嵌）
build: ## 构建 bin/zeokeel（CGO_ENABLED=0 + -tags purego）
	CGO_ENABLED=0 $(GO) build -tags purego -trimpath -buildvcs=false \
	  -ldflags "-s -w -buildid=" -o $(BIN)/zeokeel ./cmd/zeokeel
	@echo "build: $(BIN)/zeokeel (CGO_ENABLED=0, -tags purego)"

## 兼容旧名字：make cli 等于 make build
cli: build

## Wails 桌面壳。需要 GUI 工具链：pkg-config gtk+-3.0 webkit2gtk-4.1、对应的 -dev 包与 cgo。
## D24：这一步属于发布流程的桌面打包，不进 CI；产品代码本身仍为零 cgo。
environment-daemon: ## 构建 bin/environment-daemon（执行环境 daemon 的自解压 sh 制品）
	@mkdir -p $(BIN)
	CGO_ENABLED=0 $(GO) build -tags purego -trimpath -buildvcs=false \
	  -ldflags "-s -w -buildid=" -o $(BIN)/environment-daemon.payload ./apps/environment-daemon
	$(GO) run ./tools/envdaemon -in $(BIN)/environment-daemon.payload -out $(BIN)/environment-daemon
	@rm -f $(BIN)/environment-daemon.payload
	@echo "environment-daemon: $(BIN)/environment-daemon (sh stub + Go payload)"

build-desktop: icons ## 构建 bin/zeokeel-desktop（需要 GUI 工具链 + cgo）
	@pkg-config --exists gtk+-3.0 || { \
	  echo "build-desktop: missing gtk+-3.0 development files"; \
	  echo "  Debian/Ubuntu: apt-get install -y libgtk-3-dev libwebkit2gtk-4.1-dev"; \
	  exit 1; }
	@pkg-config --exists webkit2gtk-4.1 || { \
	  echo "build-desktop: missing webkit2gtk-4.1 development files"; \
	  echo "  Debian/Ubuntu: apt-get install -y libwebkit2gtk-4.1-dev"; \
	  exit 1; }
	CGO_ENABLED=1 $(GO) build -tags "$(TAGS)" -trimpath -buildvcs=false \
	  -ldflags "-s -w" -o $(BIN)/zeokeel-desktop ./apps/desktop
	@echo "build-desktop: $(BIN)/zeokeel-desktop (needs GTK3 + WebKitGTK 4.1 at run time)"

## 兼容旧名字：make desktop 等于 make build-desktop
desktop: build-desktop

## 从 logo/*.svg 生成整套图标（build/icons）：hicolor PNG、.ico、.icns、托盘、1024 母版 + manifest。
## 需要 librsvg：优先 rsvg-convert（librsvg2-bin），否则走 gdk-pixbuf 的 SVG loader。
icons: ## 从 logo/*.svg 渲染图标集到 build/icons
	python3 tools/icons/gen_icons.py --out $(ICONS) --renderer $(ICONS_RENDERER)

## Linux 安装包：tar.gz（含 install.sh/桌面入口/图标/man）与 deb 骨架，两件都在 dist/。
## 不签名不上传；签名与发布见 docs/RELEASE.md 与 .github/workflows/release.yml。
package-linux: build build-desktop ## 产出 dist/*.tar.gz 与 dist/*.deb
	rm -rf $(DIST)/stage/tar $(DIST)/stage/deb
	mkdir -p $(LINUX_TARROOT)/share/applications \
	         $(LINUX_TARROOT)/share/icons/hicolor/scalable/apps \
	         $(LINUX_TARROOT)/share/man/man1
	install -m 0755 $(BIN)/zeokeel-desktop $(LINUX_TARROOT)/zeokeel-desktop
	install -m 0755 $(BIN)/zeokeel $(LINUX_TARROOT)/zeokeel
	install -m 0755 packaging/linux/install.sh $(LINUX_TARROOT)/install.sh
	install -m 0644 packaging/deb/copyright $(LINUX_TARROOT)/COPYRIGHT.txt
	install -D -m 0644 packaging/protocol/linux-scheme-handler.desktop.fragment \
	  $(LINUX_TARROOT)/share/doc/zeokeel/protocol/linux-scheme-handler.desktop.fragment
	install -D -m 0644 packaging/protocol/README.md \
	  $(LINUX_TARROOT)/share/doc/zeokeel/protocol/README.md
	install -m 0644 packaging/linux/zeokeel.desktop.in \
	  $(LINUX_TARROOT)/share/applications/zeokeel.desktop.in
	for size in $(ICON_SIZES); do \
	  mkdir -p $(LINUX_TARROOT)/share/icons/hicolor/$${size}x$${size}/apps; \
	  install -m 0644 $(ICONS)/hicolor/$${size}x$${size}/apps/zeokeel.png \
	    $(LINUX_TARROOT)/share/icons/hicolor/$${size}x$${size}/apps/zeokeel.png; \
	done
	install -m 0644 $(ICONS)/scalable/apps/zeokeel.svg \
	  $(LINUX_TARROOT)/share/icons/hicolor/scalable/apps/zeokeel.svg
	install -m 0644 packaging/linux/zeokeel.1 packaging/linux/zeokeel-desktop.1 \
	  $(LINUX_TARROOT)/share/man/man1/
	if [ -f $(DIST)/release-notes-$(VERSION).md ]; then \
	  install -m 0644 $(DIST)/release-notes-$(VERSION).md $(LINUX_TARROOT)/release-notes.md; \
	fi
	tar --sort=name --mtime=@$(SOURCE_DATE_EPOCH) --owner=0 --group=0 --numeric-owner \
	  -C $(DIST)/stage/tar -cf - $(PKG_ID)-$(VERSION)-linux-$(ARCH) | gzip -9 -n > $(LINUX_TARBALL)
	mkdir -p $(LINUX_STAGE)/DEBIAN $(LINUX_STAGE)/usr/bin $(LINUX_STAGE)/usr/lib/zeokeel \
	         $(LINUX_STAGE)/usr/share/applications $(LINUX_STAGE)/usr/share/icons/hicolor \
	         $(LINUX_STAGE)/usr/share/man/man1 $(LINUX_STAGE)/usr/share/doc/$(PKG_ID)
	install -m 0755 $(BIN)/zeokeel-desktop $(LINUX_STAGE)/usr/lib/zeokeel/zeokeel-desktop
	ln -sfn ../lib/zeokeel/zeokeel-desktop $(LINUX_STAGE)/usr/bin/zeokeel-desktop
	install -m 0755 $(BIN)/zeokeel $(LINUX_STAGE)/usr/bin/zeokeel
	for size in $(ICON_SIZES); do \
	  mkdir -p $(LINUX_STAGE)/usr/share/icons/hicolor/$${size}x$${size}/apps; \
	  install -m 0644 $(ICONS)/hicolor/$${size}x$${size}/apps/zeokeel.png \
	    $(LINUX_STAGE)/usr/share/icons/hicolor/$${size}x$${size}/apps/zeokeel.png; \
	done
	install -D -m 0644 $(ICONS)/scalable/apps/zeokeel.svg \
	  $(LINUX_STAGE)/usr/share/icons/hicolor/scalable/apps/zeokeel.svg
	sed 's|@EXEC@|zeokeel-desktop|g' packaging/linux/zeokeel.desktop.in \
	  > $(LINUX_STAGE)/usr/share/applications/zeokeel.desktop
	chmod 0644 $(LINUX_STAGE)/usr/share/applications/zeokeel.desktop
	install -m 0644 packaging/linux/zeokeel.1 packaging/linux/zeokeel-desktop.1 \
	  $(LINUX_STAGE)/usr/share/man/man1/
	install -m 0644 packaging/deb/copyright $(LINUX_STAGE)/usr/share/doc/$(PKG_ID)/copyright
	install -D -m 0644 packaging/protocol/linux-scheme-handler.desktop.fragment \
	  $(LINUX_STAGE)/usr/share/doc/$(PKG_ID)/protocol/linux-scheme-handler.desktop.fragment
	install -D -m 0644 packaging/protocol/README.md \
	  $(LINUX_STAGE)/usr/share/doc/$(PKG_ID)/protocol/README.md
	install -m 0755 packaging/deb/postinst packaging/deb/postrm $(LINUX_STAGE)/DEBIAN/
	installed_size=$$(du -ks --exclude=DEBIAN $(LINUX_STAGE) | cut -f1); \
	sed -e 's|@PKG_ID@|$(PKG_ID)|g' \
	    -e 's|@DEB_VERSION@|$(DEB_VERSION)|g' \
	    -e 's|@ARCH@|$(ARCH)|g' \
	    -e "s|@INSTALLED_SIZE@|$$installed_size|g" \
	    packaging/deb/control.in > $(LINUX_STAGE)/DEBIAN/control
	chmod 0644 $(LINUX_STAGE)/DEBIAN/control
	# 可复现：把暂存树的时间戳钉到 SOURCE_DATE_EPOCH，dpkg-deb 才会产出相同字节。
	find $(LINUX_STAGE) -exec touch -h -d @$(SOURCE_DATE_EPOCH) {} +
	SOURCE_DATE_EPOCH=$(SOURCE_DATE_EPOCH) dpkg-deb --build --root-owner-group $(LINUX_STAGE) $(LINUX_DEB)
	@echo "package-linux: 产物"
	@echo "  $(LINUX_TARBALL)"
	@echo "  $(LINUX_DEB)"
	@echo "  未签名：签名（可选）见 docs/RELEASE.md"

## Windows 安装包：NSIS（makensis）把 dist/cross/windows-<arch>/ 里已带图标资源的
## ZeoKeel.exe 打成每用户安装包——按 %LOCALAPPDATA%\Programs\ZeoKeel 安装、建桌面与开始菜单
## 快捷方式（图标来自 logo/*.svg 渲染的 .ico）、写「添加或删除程序」条目并带卸载器。
## 图标一律在构建期从 logo/ 派生：installer 脚本、exe 资源、快捷方式用的是同一份渲染结果。
NSIS          ?= makensis
WIN_INSTALLER ?= $(DIST)/ZeoKeel-$(VERSION)-win-$(WIN_ARCH)-setup.exe
WIN_ARCH      ?= x64

## Windows 图标/版本资源：从 logo/*.svg 渲染出的 .ico 生成 .syso（RT_ICON + RT_GROUP_ICON +
## VS_VERSIONINFO），链接时由 Go 放进 .rsrc。不依赖 wails3（那要 go install 联网），也不入库。
## 需要图标时先在目标目录放好 .syso 再 go build；`make package-cross` 自动做这一步。
SYSO_DIR := $(CURDIR)/.build/syso

## darwin/windows 交叉编译产物目录布局。壳走 Wails 的 purego 后端，CGO=0 即可；
## Windows 的 exe 用 -H windowsgui 链接（GUI 子系统，不在应用后面弹控制台窗口）。
## 签名/公证在 Linux 侧完成：Windows 用 osslsigncode；macOS 用 rcodesign 签名 + 仓库自带的
## tools/release/apple_notary.py 走 Apple 的 notary HTTP API（等价 notarytool submit --wait）。
package-cross: icons ## 交叉编译 darwin/windows 并铺好签名前的目录布局
	rm -rf $(CROSS_DIR)
	@echo "package-cross: targets $(CROSS_TARGETS) (CGO_ENABLED=0, -tags purego)"
	set -e; for target in $(CROSS_TARGETS); do \
	  goos=$${target%/*}; goarch=$${target#*/}; \
	  out=$(CROSS_DIR)/$$goos-$$goarch; \
	  echo "package-cross: $$goos/$$goarch"; \
	  mkdir -p $$out; \
	  GOOS=$$goos GOARCH=$$goarch CGO_ENABLED=0 $(GO) build -tags purego -trimpath -buildvcs=false \
	    -ldflags "-s -w" -o $$out/zeokeel ./cmd/zeokeel; \
	  ldf="-s -w"; if [ "$$goos" = windows ]; then ldf="$$ldf -H windowsgui"; fi; \
	  if [ "$$goos" = windows ]; then \
	    mkdir -p $(SYSO_DIR)/$$goarch; \
	    $(GO) run ./tools/zksyso -icon $(ICONS)/zeokeel.ico \
	      -out $(SYSO_DIR)/$$goarch/windows.syso -arch $$goarch >/dev/null; \
	    cp $(SYSO_DIR)/$$goarch/windows.syso apps/desktop/zeokeel_windows_$$goarch.syso; \
	  fi; \
	  GOOS=$$goos GOARCH=$$goarch CGO_ENABLED=0 $(GO) build -tags purego -trimpath -buildvcs=false \
	    -ldflags "$$ldf" -o $$out/zeokeel-desktop ./apps/desktop; \
	  rm -f apps/desktop/zeokeel_windows_*.syso; \
	  if [ "$$goos" = darwin ]; then \
	    mac=$$out/ZeoKeel.app/Contents; \
	    mkdir -p $$mac/MacOS $$mac/Resources; \
	    mv $$out/zeokeel-desktop $$mac/MacOS/ZeoKeel; \
	    mv $$out/zeokeel $$mac/Resources/zeokeel; \
	    install -m 0644 $(ICONS)/zeokeel.icns $$mac/Resources/AppIcon.icns; \
	    sed -e 's|@VERSION@|$(VERSION)|g' -e 's|@BUNDLE_VERSION@|$(VERSION_NUMERIC)|g' \
	      packaging/macos/Info.plist.in > $$mac/Info.plist; \
	    chmod 0644 $$mac/Info.plist; \
	    grep -q 'CFBundleURLSchemes' $$mac/Info.plist || { \
	      echo "package-cross: $$mac/Info.plist lacks CFBundleURLTypes: zeokeel:// would not register" >&2; exit 1; }; \
	  else \
	    mv $$out/zeokeel-desktop $$out/ZeoKeel.exe; \
	    install -m 0644 $(ICONS)/zeokeel.ico $$out/zeokeel.ico; \
	    cp $$out/zeokeel $$out/zeokeel-cli.exe; \
	    mkdir -p $$out/build/windows; \
	    install -m 0644 $(ICONS)/zeokeel.ico $$out/build/windows/icon.ico; \
	    install -m 0644 packaging/windows/wails.exe.manifest $$out/build/windows/wails.exe.manifest; \
	    sed -e 's|@VERSION4@|$(VERSION4)|g' -e 's|@VERSION@|$(VERSION)|g' \
	      packaging/windows/info.json.in > $$out/build/windows/info.json; \
	    install -m 0644 packaging/protocol/windows-zeokeel-protocol.reg $$out/zeokeel-protocol.reg; \
	    install -m 0644 packaging/protocol/README.md $$out/PROTOCOL.md; \
	  fi; \
	done
	@echo "package-cross: Windows 布局里带 build/windows/{icon.ico,wails.exe.manifest,info.json}，供 wails3 generate syso 使用"
	@echo "package-cross: 签名在 Linux 侧完成（未配置密钥时跳过并明确提示）："
	@echo "  macOS : rcodesign sign + tools/release/apple_notary.py submit --wait（Apple HTTP notary）"
	@echo "  Windows: osslsigncode sign -pkcs12 ... + osslsigncode verify"
	@echo "  见 docs/RELEASE.md"
## Windows 安装包（NSIS）。需要 makensis；图标在构建期从 logo/ 渲染，不接受预置二进制。
## 用法：make package-cross CROSS_TARGETS=windows/amd64 && make windows-installer
## The installer packages the cross-built layout, so it builds that layout itself
## instead of relying on the caller having run package-cross first: a CI job that
## invokes only this target used to fail with "先运行 make package-cross".
windows-installer: icons ## 生成 Windows 安装包
	@set -e; \
	if [ ! -f "$(CROSS_DIR)/windows-amd64/ZeoKeel.exe" ]; then \
	  $(MAKE) package-cross CROSS_TARGETS=windows/amd64; \
	fi; \
	out=$(CROSS_DIR)/windows-amd64; \
	test -f $$out/ZeoKeel.exe || { echo "windows-installer: 先运行 make package-cross CROSS_TARGETS=windows/amd64" >&2; exit 1; }; \
	mkdir -p $(DIST); \
	$(NSIS) -V2 \
	  -DVERSION=$(VERSION) -DVERSION4=$(VERSION4) \
	  -DSTAGE=$(CURDIR)/$$out -DICON=$(CURDIR)/$(ICONS)/zeokeel.ico \
	  -DLICENCE=$(CURDIR)/packaging/windows/installer/LICENCE.txt \
	  -DOUT=$(CURDIR)/$(WIN_INSTALLER) \
	  packaging/windows/installer/zeokeel.nsi
	@echo "windows-installer: $(WIN_INSTALLER)"
	@echo "  未签名：SmartScreen 会提示；签名见 docs/RELEASE.md（osslsigncode）"


## 发布说明：优先取 CHANGELOG.md 里本版本的小节，否则按上一个 tag 到 HEAD 的提交生成。
release-notes: ## 生成 dist/release-notes-<version>.md
	mkdir -p $(DIST)
	scripts/release-notes.sh --version "$(VERSION)" --out "$(DIST)/release-notes-$(VERSION).md"

## 全量测试。TAGS 默认 gtk3（顺带编译桌面壳，需要 GUI 工具链）；纯 Go 口径用 make TAGS=purego test。
test: ## go test ./...（TAGS 默认 gtk3）
	$(GO) test -tags "$(TAGS)" ./...

## 全树竞态检测：-race 需要链接 TSAN，只有测试期打开 cgo（产物仍零 cgo）。慢，日常用 race-hot。
race: ## 全树 go test -race（慢）
	$(GO) test -tags "$(TAGS)" -race ./...

## race 热点：与 CI 的 race job 同一批并发密集包（api/core/session/terminal/sandbox/
## subprocess/shell/fs + apps/cli）。只有这一目标临时打开 cgo（TSAN 插桩）。
RACE_HOT_PKGS ?= ./packages/api/... ./packages/core/... ./packages/session/... \
                 ./packages/terminal/... ./packages/sandbox/... ./packages/subprocess/... \
                 ./packages/shell/... ./packages/fs/... ./apps/cli/...
race-hot: ## 热点包 go test -race（临时打开 cgo）
	CGO_ENABLED=1 $(GO) test -race -tags purego -count=1 -timeout 40m $(RACE_HOT_PKGS)

## 格式检查：只扫仓库自己的 Go 源码目录（不碰 .gomod / .gocache / frontend/node_modules），
## 与 CI 的 static job 同一份目录清单；有未格式化的文件即非零退出。
## 规矩：临时脚手架（zz_*.go、zz_*_test.go、*-verify2/、scratch 目录、A/B 副本）一律不得入库——
## 它们会被当成普通源码查出来，也会进 go build/go test；用完即删，别靠 .gitignore 兜。
GOFMT_DIRS ?= apps cmd internal packages third_party tools
gofmt: ## 检查 gofmt（有未格式化文件即失败）
	@unformatted=$$(gofmt -l $(GOFMT_DIRS)); \
	if [ -n "$$unformatted" ]; then \
	  echo "gofmt: 以下文件需要格式化（用 gofmt -w <文件>）："; \
	  echo "$$unformatted"; exit 1; \
	fi; \
	echo "gofmt: ok（$(GOFMT_DIRS)）"

## 静态检查：gofmt + go vet。TAGS 默认 gtk3（顺带验桌面壳能编译）；
## 纯 Go 口径（CI 用的、make verify 用的）是 make TAGS=purego vet。
vet: gofmt ## gofmt + go vet ./...
	$(GO) vet -tags "$(TAGS)" ./...

## 桌面壳口径的静态检查：-tags gtk3 + cgo，需要 GTK3/WebKitGTK 开发包（全仓唯一需要 cgo 的检查）。
vet-gtk3: gofmt ## gtk3 口径 vet（需要 GUI 工具链 + cgo）
	CGO_ENABLED=1 $(GO) vet -tags gtk3 ./...

## 交叉 vet：在 Linux 上对 darwin/windows 做 GOOS 交叉类型检查（零 cgo，CI 的 static job 同口径）。
CROSS_VET_OS ?= darwin windows
cross-vet: ## 交叉 vet（darwin/windows，零 cgo）
	@set -e; for goos in $(CROSS_VET_OS); do \
	  echo "cross-vet: $$goos/amd64"; \
	  GOOS=$$goos GOARCH=amd64 CGO_ENABLED=0 $(GO) vet -tags purego ./...; \
	done
	@echo "cross-vet: ok（$(CROSS_VET_OS)）"

## Windows 本地半边：CI 的 windows-parity.yml 在真 Windows runner 上跑受限包的
## //go:build windows 测试（ACL/Job-ConPTY/pwsh/ssh-helper）；本机上能做的只有交叉 vet
## 与交叉编译两件，真机证据仍来自那个 workflow（它不是发布产物构建，见 HANDOFF D24）。
windows-parity: ## Windows 本地半边（交叉 vet + 交叉编译，真机跑在 windows-parity.yml）
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 $(GO) vet -tags purego ./...
	@set -e; for target in amd64 arm64; do \
	  echo "windows-parity: windows/$$target"; \
	  GOOS=windows GOARCH=$$target CGO_ENABLED=0 $(GO) build -tags purego -trimpath \
	    -buildvcs=false -ldflags "-s -w -H windowsgui" \
	    -o $(BIN)/windows-$$target/zeokeel-desktop.exe ./apps/desktop; \
	  GOOS=windows GOARCH=$$target CGO_ENABLED=0 $(GO) build -tags purego -trimpath \
	    -buildvcs=false -ldflags "-s -w" -o $(BIN)/windows-$$target/zeokeel.exe ./cmd/zeokeel; \
	done
	@echo "windows-parity: ok（真机行为测试见 .github/workflows/windows-parity.yml）"

## 提交前门禁：gofmt + vet(purego) + parity + wire-audit + capaudit。全只读/幂等，
## 不写代码、不跑浏览器；需要 make frontend 装好的 frontend/node_modules 与 DSH 源码（parity/capaudit）。
## 预计耗时见 README「如何验证」与 docs/GETTING-STARTED.md §6。
verify: ## 提交前门禁：gofmt + vet(purego) + parity + wire-audit + capaudit
	@$(MAKE) --no-print-directory gofmt
	@$(MAKE) --no-print-directory TAGS=purego vet
	@$(MAKE) --no-print-directory parity
	@$(MAKE) --no-print-directory wire-audit
	@$(MAKE) --no-print-directory capaudit
	@echo "verify: ok（gofmt / vet purego / parity / wire-audit / capaudit）"

## 完整门禁：verify 的全部，再加 gtk3 vet（桌面壳口径）、交叉 vet、全量 test、race 热点。
## 分钟级（本机 4 核约 6–12 分钟），提交前跑 verify、发版/大改跑 verify-full。
verify-full: ## verify + gtk3 vet + 交叉 vet + 全量 test + race 热点（分钟级）
	@$(MAKE) --no-print-directory verify
	@$(MAKE) --no-print-directory vet-gtk3
	@$(MAKE) --no-print-directory cross-vet
	@$(MAKE) --no-print-directory TAGS=purego test
	@$(MAKE) --no-print-directory race-hot
	@echo "verify-full: ok（verify + gtk3 vet + cross-vet + test + race-hot）"

## 远端 SSH helper 制品（D10）：交叉编译随发布物分发的 POSIX helper 并列出摘要。
## 部署方式：把对应目标的三元组目录里的 ssh-helper 传到远端固定路径，
## 在 ssh 行配置 helper=<该路径>、helperHash=<SHA256SUMS 里的摘要>；客户端校验
## helper 上报的摘要与之一致，不一致即拒绝连接（DSH 同语义，DSH 不自行下载 helper）。
ssh-helper:
	@mkdir -p $(BIN)/ssh-helper
	set -e; for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
	  os=$${target%/*}; arch=$${target#*/}; \
	  CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -tags purego \
	    -o $(BIN)/ssh-helper/$$os-$$arch/ssh-helper ./apps/ssh-helper; \
	done
	cd $(BIN)/ssh-helper && find . -type f -name ssh-helper | sort | xargs sha256sum > SHA256SUMS
	@cat $(BIN)/ssh-helper/SHA256SUMS

## 重新生成 docs/PARITY.md（加 DSH=<源码目录> 时同时重建 docs/dsh-packages.json）
parity:
	$(GO) run ./tools/dshinv $(if $(DSH),-dsh $(DSH))

## PARITY 一致性门槛（D22）：标 done 却列未移植项、或有实现却没 PARITY.md 即失败；不用 DSH 源码。
parity-check:
	$(GO) run ./tools/dshinv -check

## 文档与目标一致性（只读，毫秒级）：README.md / docs/*.md 里写的每个 `make <目标>` 必须真实存在，
## 且每个真实目标都要出现在 `make help` 里。改文档或加目标后跑一次，防止两边再次漂移。
docs-targets:
	@refs=$$( { grep -ohE '^[ 	]*(`|\$$)?make [a-z0-9][a-z0-9_.-]*' README.md docs/*.md; \
	            grep -ohE '[`$$|;&(]make [a-z0-9][a-z0-9_.-]*' README.md docs/*.md; } \
	          | sed -E 's/^[ 	]*//; s/^[`$$|;&(]//; s/^make //' | sort -u ); \
	real=$$(awk '/^[a-z0-9][a-z0-9_.-]*:/{ t = $$1; sub(/:.*/, "", t); print t }' $(MAKEFILE_LIST) | sort -u); \
	missing=""; \
	for r in $$refs; do printf '%s\n' "$$real" | grep -qx "$$r" || missing="$$missing $$r"; done; \
	if [ -n "$$missing" ]; then \
	  echo "docs-targets: 文档提到但 Makefile 里没有的目标：$$missing"; exit 1; \
	fi; \
	helped=$$(awk $(HELP_AWK) $(MAKEFILE_LIST) | awk '{ print $$1 }'); \
	undocumented=""; \
	for t in $$real; do printf '%s\n' "$$helped" | grep -qx "$$t" || undocumented="$$undocumented $$t"; done; \
	if [ -n "$$undocumented" ]; then \
	  echo "docs-targets: 这些目标没有 make help 说明：$$undocumented"; exit 1; \
	fi; \
	echo "docs-targets: ok（文档里的 make 目标都存在，且每个目标都有 help 说明）"

## 线协议审计：DSH 的 Typert 描述符 vs Go 的 gateway 注册（只读）；线格式不同则退出非零，可当门槛。
## 需要 frontend/node_modules（make frontend）。报告 docs/WIRE-AUDIT.md 是生成物。
wire-audit:
	$(GO) run ./tools/wireaudit

## 同上，但「提示项」（多一个键 / 少一个可选键）也算失败。
wire-audit-strict:
	$(GO) run ./tools/wireaudit -strict

## 能力面审计：DSH 包 vs Go 实现（入口/服务/事件/Remote/工具/配置/命令/技能）。只读，不构建不运行。
## 需要 DSH=<源码目录>（或用 $DSH）；Remote 面需要 frontend/node_modules（make frontend）。
## 「仅 DSH 有」非空即退出 1，可当门槛。报告 docs/CAPABILITY-AUDIT.md 是生成物。
capaudit:
	$(GO) run ./tools/capaudit $(if $(DSH),-dsh $(DSH))

## 同上，但只报告（-warn-only）：缺口多的时候先看报告、不拦流水线。
capaudit-warn:
	$(GO) run ./tools/capaudit -warn-only $(if $(DSH),-dsh $(DSH))

## 隐私出站审计：在隔离的网络命名空间里跑首屏 + 一轮对话（本地 mock），断言只连回环。
## 证据、判定口径与离线配方见 docs/PRIVACY.md；需要 unshare/ip/ss/curl/python3。
privacy: build ## tools/privacy/egress-check.sh（只连回环即通过）
	./tools/privacy/egress-check.sh

## 浏览器端到端旅程（两段，任何一条断言不成立即非零退出）。需要 Node + playwright：
##   PLAYWRIGHT=<playwright 包目录> PLAYWRIGHT_BROWSERS_PATH=<浏览器目录> make e2e-journey
## 两个变量缺省指向本机的 /root/.cache/zeokeel-scratch/pw，可用环境变量覆盖。
e2e-journey: e2e-first-run e2e-chat ## 两段真实浏览器旅程（首屏 + 真实一轮对话）

## 1/2：空 HOME 起真实宿主，走首屏/工作区/会话输入/远程登录面/交付路由/插件页/设置页
## （空 HOME 无凭据，所以只断言 UI 就绪，不发模型请求）。
e2e-first-run: build ## 旅程 1/2：空 HOME 首屏/工作区/会话输入/远程登录面/交付路由/插件+设置页
	ZEOKEEL_BIN=$(abspath $(BIN))/zeokeel node tools/e2e/journey-first-run.mjs

## 2/2：浏览器里真实发一轮 prompt。模型往返由进程内假 Messages 端点（只监听 127.0.0.1）
## 承担，凭据是测试内假 key（DEEPSEEK_BASE_URL/DEEPSEEK_API_KEY），不触外网。
## 断言：用户消息上屏、助手文本逐块上屏、工具卡片（read 真读工作区文件）、收尾回答、
## 本轮结束状态，以及假端点侧「prompt 真的发出去了、工具结果真的回传了」。
e2e-chat: build ## 旅程 2/2：浏览器里真发一轮 prompt（假 Messages 端点，不触外网）
	ZEOKEEL_BIN=$(abspath $(BIN))/zeokeel node tools/e2e/journey-chat.mjs

## 能力冒烟：真实 web profile + 令牌登录直呼 /api（一元 + /api/remote.mux 流），
## 把会话/模型/工具/子代理/作业/计划待办/定时/团队/工作流/MCP/文档附件/插件/交付
## 十三组能力端到端真跑一遍，逐项断言 DSH 语义（不只 200）。模型往返由进程内假
## Messages 端点承担（假 key + 回环 baseURL，不触外网）。失败即非零退出。
##   ZEOKEEL_SKIP_SLOW=1 跳过定时投递的等待；ZK_E2E_DEBUG=1 把每轮 follow 帧落盘。
e2e-capabilities: build ## 十三组能力端到端冒烟（真实 web profile + 令牌直呼 /api）
	ZEOKEEL_BIN=$(abspath $(BIN))/zeokeel node tools/e2e/capabilities.mjs

## 与已发布 DSH 的双向互通终验（docs/INTEROP.md）：DSH 读 ZeoKeel 写的会话、
## ZeoKeel 读 DSH 写的会话（事件逐值相等）、zstd 与明文 .jsonl 两种编码各双向、
## 以及两种 encodingMismatch 拒绝在两边逐字相同。失败即非零退出；没有已发布
## DSH 包或 node 时打印 skipped 并以 0 退出。明细落盘在 ZEOKEEL_INTEROP_DIR。
e2e-interop: ## 与已发布 DSH 的双向互通终验（会话/编码/拒绝文案，见 docs/INTEROP.md）
	bash tools/e2e/interop.sh

## Remote 方法运行时对照矩阵：对 docs/WIRE-AUDIT.md 里两边都有的**全部**方法，在 ZeoKeel 与
## 已发布 DSH 两个真实宿主上各调一次最小合法请求，比较 {ok, code, body-shape}；真实差异 > 0
## 即非零退出（-warn 只报告）。报告 docs/REMOTE-MATRIX.md 是生成物。
## 需要 frontend/node_modules（make frontend）、node 与已发布的 DSH 包（DSH_BIN 可覆盖）。
e2e-remote-matrix: build ## Remote 方法运行时对照矩阵（两侧真宿主逐方法比对）
	node tools/e2e/remote-matrix.mjs

## 模型工具面的运行时对照：两侧各起一次真实 web profile，用回环假 Messages 端点截下模型
## 请求体里的 tools 数组并逐字段比对（顺序/描述原文/input_schema/plan 模式/preset 影响）。
## 出现真实缺陷即非零退出；报告 docs/TOOL-MATRIX.md 是生成物。需要 node 与已发布 DSH 包。
e2e-tool-matrix: build ## 工具面运行时对照（两侧 tools 数组逐字段比对）
	node tools/e2e/tool-matrix.mjs

## 首屏逐字节轨迹比对（HANDOFF §4）：空 home 起 ZeoKeel，用 tools/dshrecord 录一遍首屏，
## 再与 testdata/dsh/boot-empty-home.ndjson 比对。响应体字段有任何差异即非零退出；
## 键序 / 进程内 schema uid 编号 / D26 entry 顺序等「非字段」差异单列，不参与退出码。
e2e-boot: build ## 空 home 首屏响应体与 DSH 参考轨迹逐字段比对（需要 python3）
	rm -rf $(BIN)/boot-trace
	bash tools/e2e/boot-trace.sh zk $(BIN)/boot-trace
	python3 tools/e2e/compare-boot.py testdata/dsh/boot-empty-home.ndjson $(BIN)/boot-trace/trace.ndjson

## 桌面壳冒烟门槛（Xvfb）：真跑 bin/zeokeel-desktop（脚本自己调 make build-desktop），用
## tools/desktop-probe 断言 ① 首屏 elements>500 且 bigBoxes>10 ② WebKit console 无异常
## ③ /api/remote.mux 拿到 101 且一帧进一帧回 ④ 窗口截图不是纯白。证据归档 .local/desktop-probe/。
## 默认先跑自检：正确编码的对照源必须 PASS、丢掉 content-encoding 的对照源必须 FAIL。
## 无 X / 无 GTK 开发包时打印原因并 exit 0（不假过）；--require 可把 skip 当失败。
e2e-desktop: ## 桌面壳首屏冒烟门槛（Xvfb + WebKitGTK 探针，见 docs/DESKTOP.md）
	bash tools/desktop-probe/smoke.sh

## 只清构建产物（bin/），不动打包物与图标缓存
clean: ## 清掉 bin/
	rm -rf $(BIN)

## 连打包中间物一起清（dist/ 与生成的图标）
distclean: clean
	rm -rf $(DIST) build/icons
