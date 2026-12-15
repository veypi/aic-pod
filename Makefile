# ==============================================================================
# AIC 打包流程
#
# 产品：
#   desktop（主产品，aic-*）     : Electron 壳 + Go 后端子进程（win 托盘 / mac 菜单栏常驻）
#   cli（aic-cli-*）             : 命令行 host agent
#   docker（veypi/aic-pod）      : 容器内运行 cli
#
# 构建产物（dist/）：
#   aic-desktop-mac-<arch>.dmg          desktop mac（electron-builder，dmg）
#   aic-desktop-win-<arch>.exe          desktop windows（NSIS）
#   aic-desktop-linux-<arch>.AppImage   desktop linux
#   aic-cli-<os>-<arch>          cli 全平台
#
# 版本：desktop 版本 = desktop/package.json（Makefile desktop-version 自动同步 git 版本），
# ==============================================================================

APP_NAME    := aic
CLI_NAME    := aic-cli
BIN_DIR     := dist
MAIN_DIR    := ./cmd/aic
DESKTOP_DIR := ./desktop
# 预装包设备程序源码目录：取 go 模块解析结果（go.mod 锁定的 aic-skills 版本）——
# CI 从 module cache 取，go.work 本地则指向同级 ../aic-skills；不依赖同级目录存在。
SKILLS_DIR  ?= $(shell go list -m -f '{{.Dir}}' github.com/veypi/aic-skills 2>/dev/null || echo ../aic-skills)
DOCKER_IMAGE ?= veypi/aic-pod

GOHOSTOS   := $(shell go env GOHOSTOS)
GOHOSTARCH := $(shell go env GOHOSTARCH)
# 后端二进制名：go build 显式 -o 不会自动补 .exe（仅默认命名会），Windows 必须显式带扩展名
# （壳与终端都使用同一个 aic，dev = desktop/bin/aic，打包 = resources/cli/aic）
# Go 后端二进制名：与 CLI 同名（aic），桌面壳与终端共用同一个二进制。
BACKEND_BIN := aic$(if $(filter windows,$(GOHOSTOS)),.exe,)
# VERSION：git 版本（tag 优先，无 tag 时为短 commit hash），注入 cli 产物与 desktop/package.json
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
# Windows 资源版本号：纯数字点分（go-winres 不接受 dirty 后缀）
WIN_VERSION := $(shell echo $(VERSION) | sed 's/^v//; s/-.*//')
LDFLAGS    := -s -w -X github.com/veypi/aic-pod/core/cfg.Version=$(VERSION)
# CGO_ENABLED=0：产物纯静态，不绑定 glibc 版本。
# 起因（2026-12-10）：linux-amd64 在 ubuntu runner 上原生编译，CGO 默认开 → 动态链接 glibc
# 且要求 GLIBC_2.34；CentOS 7（glibc 2.17）根本跑不起来，而 linux-arm64 因为是交叉编译
# 反而是静态的——同一批产物链接方式不一致。统一关 CGO 后所有平台产物都可直接跑。
# 代价：Go 走纯 Go DNS 解析器（读 /etc/resolv.conf + /etc/hosts，不走 NSS 模块）——
# 对设备场景无影响（Docker 内嵌 DNS、/etc/hosts 都是标准 DNS/hosts 源）。
export CGO_ENABLED := 0


.PHONY: build cli-all desktop-all release clean help \
        docker-build docker-build-arm64 docker-push run-docker-test \
        cli-windows-amd64
# 注意：cli-<os>-<arch> / desktop-<os>-<arch> 等模式目标（cli-%/desktop-%/desktop-darwin-%/...）
# 不能列入 .PHONY——make 3.81 对 phony 目标只认显式规则，模式规则匹配的 phony 目标
# 会报 "Nothing to be done"（3.82 修复）。

# ==============================================================================
# cli（aic-cli-*，纯 Go 交叉编译）
# ==============================================================================

build:
	@mkdir -p $(BIN_DIR)
	go build -ldflags "$(LDFLAGS)" -o "$(BIN_DIR)/$(CLI_NAME)-$(GOHOSTOS)-$(GOHOSTARCH)" $(MAIN_DIR)
	@echo "→ $(BIN_DIR)/$(CLI_NAME)-$(GOHOSTOS)-$(GOHOSTARCH)"

cli-all: cli-linux-amd64 cli-linux-arm64 cli-darwin-amd64 cli-darwin-arm64 cli-windows-amd64

# 通用跨平台模板：make cli-<os>-<arch>
cli-%:
	@mkdir -p $(BIN_DIR)
	@os=$$(echo $* | cut -d- -f1); arch=$$(echo $* | cut -d- -f2-); \
	ext=""; [ "$$os" = "windows" ] && ext=".exe"; \
	GOOS=$$os GOARCH=$$arch go build -ldflags "$(LDFLAGS)" -o "$(BIN_DIR)/$(CLI_NAME)-$$os-$$arch$$ext" $(MAIN_DIR)
	@echo "→ $(BIN_DIR)/$(CLI_NAME)-$*"

# 官方预装包（browser/cua）的设备程序：在 aic-skills 根模块内构建（设备上独立
# 构建才需要 src/go.mod.example）。产物 = dist/skill-bin/<os>-<arch>/<pkg>/<程序>[.exe]
# + aic-skill-bin-<os>-<arch>.tar.gz（CLI 发行附带，解到 aic-cli 同目录即可）。
# Pod 启动定版时把 <资源目录>/<pkg>/ 铺进包内 bin/（见 libs/host/command_preinstall.go）。
skill-bin-%:
	@os=$$(echo $* | cut -d- -f1); arch=$$(echo $* | cut -d- -f2-); \
	out="$(abspath $(BIN_DIR))/skill-bin/$$os-$$arch"; \
	rm -rf "$$out"; \
	skills_dir=$$(go list -m -f '{{.Dir}}' github.com/veypi/aic-skills) || exit 1; \
	test -d "$$skills_dir" || { echo "aic-skills 模块目录不可用：$$skills_dir" >&2; exit 1; }; \
	for pkg in browser cua; do \
		ext=""; [ "$$os" = "windows" ] && ext=".exe"; \
		mkdir -p "$$out/$$pkg"; \
		(cd "$$skills_dir" && GOOS=$$os GOARCH=$$arch go build -ldflags "-s -w" -o "$$out/$$pkg/$$pkg$$ext" ./$$pkg/src) || exit 1; \
		if [ "$$pkg" = "cua" ]; then \
			(cd "$$skills_dir" && GOOS=$$os GOARCH=$$arch go build -ldflags "-s -w" -o "$$out/cua/cua_cast$$ext" ./cua/src/cua_cast) || exit 1; \
		fi; \
	done; \
	stage=".skill-bin-pack-$$os-$$arch"; \
	rm -rf "$(BIN_DIR)/$$stage"; mkdir -p "$(BIN_DIR)/$$stage"; cp -R "$$out" "$(BIN_DIR)/$$stage/skill-bin"; \
	(cd $(BIN_DIR) && tar -czf "aic-skill-bin-$$os-$$arch.tar.gz" -C "$$stage" skill-bin); \
	rm -rf "$(BIN_DIR)/$$stage"
	@echo "→ $(BIN_DIR)/skill-bin/$* + aic-skill-bin-$*.tar.gz"

skill-bin-all: skill-bin-linux-amd64 skill-bin-linux-arm64 skill-bin-darwin-amd64 skill-bin-darwin-arm64 skill-bin-windows-amd64

# Desktop 随包资源（vendor/skill-bin 已 gitignore；extraResources → resources/skill-bin）
skill-bin-desktop: skill-bin-$(GOHOSTOS)-$(GOHOSTARCH)
	@rm -rf $(DESKTOP_DIR)/vendor/skill-bin
	@mkdir -p $(DESKTOP_DIR)/vendor
	@cp -R $(BIN_DIR)/skill-bin/$(GOHOSTOS)-$(GOHOSTARCH) $(DESKTOP_DIR)/vendor/skill-bin
	@echo "→ $(DESKTOP_DIR)/vendor/skill-bin"

# windows 资源（icon + version info，go-winres）
cli-windows-amd64:
	@mkdir -p $(BIN_DIR)
	@echo "→ generating Windows resources (icon + version info)..."
	cd $(MAIN_DIR) && go-winres make --in ../../resources/winres.json --arch amd64 \
		--product-version $(WIN_VERSION) --file-version $(WIN_VERSION) --out rsrc
	GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o "$(BIN_DIR)/$(CLI_NAME)-windows-amd64.exe" $(MAIN_DIR)
	@echo "→ $(BIN_DIR)/$(CLI_NAME)-windows-amd64.exe"

# ==============================================================================
# MyGo 桌面版（界面 + 执行层同进程，一个 Go 程序）
#
# 产物形态（2026-12-16 定）：
#   macOS  ：.app 一个二进制两用——Finder 双击进界面，终端里就是 aic 命令行。
#   Windows：桌面版纯 GUI（GUI 子系统，无控制台、无安装器，单 exe 分发）；
#            命令行用 make cli-windows-amd64 单独下载（console 子系统），
#            桌面版不内嵌、也不兼任 CLI（GUI 子系统 stdout 不通、cmd 不等退出）。
# ==============================================================================

mygo-darwin-arm64:
	go tool mygo build -platform darwin/arm64 -skip-dmg -sign -
	@echo "→ $(BIN_DIR)/darwin-arm64/ivec ai.app"

# Windows 桌面版：不出 NSIS 安装器，只要单 exe。
mygo-windows-amd64:
	go tool mygo build -platform windows/amd64 -skip-installer
	@echo "→ $(BIN_DIR)/windows-amd64/ivec ai.exe"

.PHONY: mygo-darwin-arm64 mygo-windows-amd64

# ==============================================================================
# desktop（aic-* 主产品，Electron 壳 + Go 后端子进程）
#
# 架构：Electron 主进程（main.js）spawn Go 后端二进制（bin/aic，即 cmd/aic
# 编译产物），经 AIC_PORT_FILE 握手后加载本地壳页面；窗口控制走 preload IPC。
# 打包：electron-builder（须在目标平台构建，无法交叉），产物 dist/aic-desktop-*。
# ==============================================================================

# Go 后端二进制：dev 运行（desktop/bin/）与 electron-builder extraResources
# （resources/backend/）共用。先清掉两侧旧名，避免跨平台残留被打进包。
# MCP manager 直接启动官方服务；上游运行依赖由 Desktop 分发或 CLI 用户安装。
backend-bin:
	@mkdir -p $(DESKTOP_DIR)/bin
	@rm -f $(DESKTOP_DIR)/bin/aic-backend $(DESKTOP_DIR)/bin/aic-backend.exe $(DESKTOP_DIR)/bin/aic $(DESKTOP_DIR)/bin/aic.exe
	go build -ldflags "$(LDFLAGS)" -o "$(DESKTOP_DIR)/bin/$(BACKEND_BIN)" $(MAIN_DIR)
	@echo "→ $(DESKTOP_DIR)/bin/$(BACKEND_BIN)"

# CLI 与后端是同一个二进制（cmd/aic）：backend-bin 产出的 desktop/bin/aic 同时供
# 桌面壳（spawn `aic start -foreground`）与终端使用；安装时把它所在目录加入 PATH。
cli-bin: backend-bin

# electron-builder 依赖安装（node_modules）
desktop-deps:
	cd $(DESKTOP_DIR) && npm install

# cua-driver 发行物同步（固定版本 + sha256 校验；desktop/vendor/cua 已 gitignore）
cua-sync:
	cd $(DESKTOP_DIR) && node scripts/sync-cua.mjs

runtime-sync:
	cd $(DESKTOP_DIR) && npm run runtime-sync

# 同步 git 版本到 package.json（electron-builder 产物版本取自 package.json）
desktop-version:
	@node -e "const fs=require('fs');const p=JSON.parse(fs.readFileSync('$(DESKTOP_DIR)/package.json','utf8'));p.version='$(VERSION)'.replace(/^v/,'');fs.writeFileSync('$(DESKTOP_DIR)/package.json',JSON.stringify(p,null,2)+'\n')"

.PHONY: backend-bin cli-bin desktop-deps desktop-version cua-sync runtime-sync skill-bin-all skill-bin-desktop

desktop-all: desktop-darwin-amd64 desktop-darwin-arm64 desktop-windows-amd64

# macOS：dmg（electron-builder，arm64 runner 构建 arm64 / x64 runner 构建 x64）
desktop-darwin-%:
	$(MAKE) desktop-version backend-bin cli-bin skill-bin-desktop
	@arch=$$(echo $* | sed 's/amd64/x64/'); \
	cd $(DESKTOP_DIR) && npx electron-builder --mac --$$arch
	cd $(DESKTOP_DIR) && node scripts/check-asar.mjs
	@echo "→ $(BIN_DIR)/aic-desktop-mac-$*.dmg"

# Windows：NSIS exe（需 Windows runner / wine）
desktop-windows-%:
	$(MAKE) desktop-version backend-bin cli-bin skill-bin-desktop
	cd $(DESKTOP_DIR) && npx electron-builder --win
	cd $(DESKTOP_DIR) && node scripts/check-asar.mjs
	@test -f $(BIN_DIR)/win-unpacked/resources/cli/aic.exe || { echo "✗ 打包缺 resources/cli/aic.exe（backend-bin 命名回归？）"; exit 1; }
	@echo "→ $(BIN_DIR)/aic-desktop-win-$*.exe"

# Linux：AppImage（需 Linux runner）
desktop-linux-%:
	$(MAKE) desktop-version backend-bin cli-bin skill-bin-desktop
	cd $(DESKTOP_DIR) && npx electron-builder --linux
	cd $(DESKTOP_DIR) && node scripts/check-asar.mjs
	@echo "→ $(BIN_DIR)/aic-desktop-linux-$*.AppImage"


# ==============================================================================
# Docker（容器内运行 cli）
# ==============================================================================

docker-build: cli-linux-amd64
	docker build --platform linux/amd64 --build-arg TARGETARCH=amd64 \
		-t $(DOCKER_IMAGE):$(VERSION) \
		-t $(DOCKER_IMAGE):latest \
		.
	@echo "→ $(DOCKER_IMAGE):$(VERSION) + latest"

docker-build-arm64: cli-linux-arm64
	docker build --platform linux/arm64 --build-arg TARGETARCH=arm64 \
		-t $(DOCKER_IMAGE):$(VERSION)-arm64 \
		-t $(DOCKER_IMAGE):latest \
		.
	@echo "→ $(DOCKER_IMAGE):$(VERSION)-arm64 + latest"

docker-push:
	docker push $(DOCKER_IMAGE):$(VERSION)
	docker push $(DOCKER_IMAGE):latest
	@echo "→ pushed $(DOCKER_IMAGE):$(VERSION) + latest"

run-docker-test:
	@case $$(uname -m) in \
		x86_64) make docker-build ;; \
		arm64|aarch64) make docker-build-arm64 ;; \
	esac
	docker run --rm \
		--env-file .env \
		$(DOCKER_IMAGE):latest

# ==============================================================================
# Release / Clean
# ==============================================================================

release: cli-all skill-bin-all desktop-all
	gh release create $(VERSION) \
		--title "$(VERSION)" \
		--generate-notes \
		$(wildcard $(BIN_DIR)/aic-cli-* $(BIN_DIR)/aic-desktop-* $(BIN_DIR)/aic-skill-bin-*)
	@echo "→ GitHub release $(VERSION) created"

clean:
	rm -rf $(BIN_DIR)
	rm -f $(MAIN_DIR)/rsrc_windows_*.syso
	@echo "cleaned $(BIN_DIR)"

help:
	@echo "Usage:"
	@echo "  make                  build cli for current platform ($(GOHOSTOS)/$(GOHOSTARCH))"
	@echo "  make cli-all          cross-compile cli (linux/darwin/windows × amd64/arm64)"
	@echo "  make desktop-all      build desktop (darwin amd64/arm64 + windows amd64)"
	@echo "  make desktop-darwin-amd64 / -arm64   macOS dmg（electron-builder，须在 mac 构建）"
	@echo "  make desktop-windows-amd64           Windows NSIS exe（须在 windows 构建）"
	@echo "  make desktop-linux-amd64             Linux AppImage（须在 linux 构建）"
	@echo "  make mygo-darwin-arm64  MyGo 桌面版 macOS .app（ad hoc 签名，不出 dmg）"
	@echo "  make mygo-windows-amd64 MyGo 桌面版 Windows 单 exe（无安装器；CLI 用 cli-windows-amd64）"
	@echo "  make backend-bin      build Go 二进制 → desktop/bin/aic（dev 运行，CLI 与后端同一份）"
	@echo "  make docker-build     build docker image ($(DOCKER_IMAGE):$(VERSION))"
	@echo "  make docker-build-arm64 build linux/arm64 docker image"
	@echo "  make docker-push      push docker image"
	@echo "  make run-docker-test  test docker image locally (auto arch, loads .env)"
	@echo "  make release          cross-compile (cli + desktop) + Chrome Extension + GitHub release"
	@echo "  make clean            remove $(BIN_DIR)/"
