# ==============================================================================
# AIC 构建与发布
#
# 产品：
#   desktop：MyGo 单进程桌面版（界面 + 执行层）
#   cli：纯 Go 命令行 host agent
#   docker：veypi/aic-pod
#
# 版本来自 git describe，通过 -X 注入 CLI，通过 mygo build -version 注入桌面包。
# ==============================================================================

APP_NAME    := aic
CLI_NAME    := aic-cli
BIN_DIR     := dist
MAIN_DIR    := ./cmd/aic
SKILLS_DIR  ?= $(shell go list -m -f '{{.Dir}}' github.com/veypi/aic-skills 2>/dev/null || echo ../aic-skills)
DOCKER_IMAGE ?= veypi/aic-pod

GOHOSTOS   := $(shell go env GOHOSTOS)
GOHOSTARCH := $(shell go env GOHOSTARCH)
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
WIN_VERSION := $(shell echo $(VERSION) | sed 's/^v//; s/-.*//')
LDFLAGS    := -s -w -X github.com/veypi/aic-pod/core/cfg.Version=$(VERSION)

# CLI 与 Windows/Linux Desktop 保持 CGO_ENABLED=0；只有 Darwin Desktop 在
# mygo-darwin-arm64 覆盖为 CGO_ENABLED=1，以 CoreBluetooth 提供 Nearby。
# 桌面版 Linux 经 MyGo/purego 动态链接 libc，静态检查只针对 CLI。
export CGO_ENABLED := 0

# 本地桌面构建默认 ad-hoc 且不公证；CI 注入 Developer ID 与 MYGO_NOTARIZE=1。
MYGO_SIGN ?= -
MYGO_NOTARIZE ?= 0
MYGO_NOTARIZE_FLAG := $(if $(filter 1 true yes,$(MYGO_NOTARIZE)),,-skip-notarize)

.PHONY: build cli-all mygo-all release clean help \
        docker-build docker-build-arm64 docker-push run-docker-test \
        cli-windows-amd64 mygo-darwin-arm64 mygo-windows-amd64 mygo-linux-amd64 \
        cua-sync skill-bin-all

# ==============================================================================
# CLI
# ==============================================================================

build:
	@mkdir -p $(BIN_DIR)
	go build -ldflags "$(LDFLAGS)" -o "$(BIN_DIR)/$(CLI_NAME)-$(GOHOSTOS)-$(GOHOSTARCH)" $(MAIN_DIR)
	@echo "→ $(BIN_DIR)/$(CLI_NAME)-$(GOHOSTOS)-$(GOHOSTARCH)"

cli-all: cli-linux-amd64 cli-linux-arm64 cli-darwin-amd64 cli-darwin-arm64 cli-windows-amd64

cli-%:
	@mkdir -p $(BIN_DIR)
	@os=$$(echo $* | cut -d- -f1); arch=$$(echo $* | cut -d- -f2-); \
	ext=""; [ "$$os" = "windows" ] && ext=".exe"; \
	GOOS=$$os GOARCH=$$arch go build -ldflags "$(LDFLAGS)" -o "$(BIN_DIR)/$(CLI_NAME)-$$os-$$arch$$ext" $(MAIN_DIR)
	@echo "→ $(BIN_DIR)/$(CLI_NAME)-$*"

# Windows CLI 使用 console 子系统，与纯 GUI 桌面版是两个独立产物。
cli-windows-amd64:
	@mkdir -p $(BIN_DIR)
	@echo "→ generating Windows resources (icon + version info)..."
	cd $(MAIN_DIR) && go-winres make --in ../../resources/winres.json --arch amd64 \
		--product-version $(WIN_VERSION) --file-version $(WIN_VERSION) --out rsrc
	@GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o "$(BIN_DIR)/$(CLI_NAME)-windows-amd64.exe" $(MAIN_DIR); \
		rc=$$?; rm -f $(MAIN_DIR)/rsrc_*.syso; exit $$rc
	@echo "→ $(BIN_DIR)/$(CLI_NAME)-windows-amd64.exe"

# ==============================================================================
# 官方预装包设备程序（仅桌面 go:embed 使用；纯 CLI 不带设备程序）
# ==============================================================================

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
			if [ "$$os" = "darwin" ] && [ "$$(uname -s)" = "Darwin" ] && command -v xcrun >/dev/null 2>&1; then \
				c_arch="arm64"; [ "$$arch" = "amd64" ] && c_arch="x86_64"; \
				(cd "$$skills_dir" && CGO_ENABLED=1 CC="xcrun clang -arch $$c_arch" GOOS=$$os GOARCH=$$arch go build -ldflags "-s -w" -o "$$out/cua/cua_cast$$ext" ./cua/src/cua_cast) || exit 1; \
			else \
				(cd "$$skills_dir" && CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -ldflags "-s -w" -o "$$out/cua/cua_cast$$ext" ./cua/src/cua_cast) || exit 1; \
			fi; \
			if [ "$$os" = "darwin" ] && command -v xcrun >/dev/null 2>&1; then \
				c_arch="arm64"; [ "$$arch" = "amd64" ] && c_arch="x86_64"; \
				xcrun clang -fobjc-arc -O2 -mmacosx-version-min=12.3 -arch "$$c_arch" \
					-framework Foundation -framework CoreGraphics -framework CoreMedia \
					-framework VideoToolbox -framework ScreenCaptureKit -framework AppKit \
					"$$skills_dir/cua/native/cua_sck.m" -o "$$out/cua/cua_sck" || exit 1; \
			fi; \
		fi; \
	done
	@echo "→ $(BIN_DIR)/skill-bin/$*"

skill-bin-all: skill-bin-linux-amd64 skill-bin-linux-arm64 skill-bin-darwin-amd64 skill-bin-darwin-arm64 skill-bin-windows-amd64

# ==============================================================================
# MyGo 桌面版
# ==============================================================================

# 生成 core/cuares/embed/<平台>：cua/cua_cast 启动器 + 固定版本 cua-driver。
# 生成物不入库；干净 checkout 由本目标重建。
mygo-resources-%: skill-bin-%
	@os=$$(echo $* | cut -d- -f1); arch=$$(echo $* | cut -d- -f2-); \
	rm -rf "core/cuares/embed/$$os-$$arch"; \
	mkdir -p "core/cuares/embed/$$os-$$arch/bin"; \
	cp -R "$(BIN_DIR)/skill-bin/$$os-$$arch/browser/." "core/cuares/embed/$$os-$$arch/bin/"; \
	cp -R "$(BIN_DIR)/skill-bin/$$os-$$arch/cua/." "core/cuares/embed/$$os-$$arch/bin/"
	node build/scripts/sync-cua.mjs --platform $*
	@os=$$(echo $* | cut -d- -f1); arch=$$(echo $* | cut -d- -f2-); \
	src=$$(if [ "$$os" = "darwin" ]; then echo "resources/darwin/aic_cua"; else echo "resources/$$os-$$arch/aic_cua"; fi); \
	mkdir -p "core/cuares/embed/$$os-$$arch/aic_cua"; \
	cp -R "$$src/." "core/cuares/embed/$$os-$$arch/aic_cua/"
	@echo "→ core/cuares/embed/$*"

mygo-darwin-arm64: mygo-resources-darwin-arm64
	CGO_ENABLED=1 GOFLAGS=-tags=aic_desktop go tool mygo build -platform darwin/arm64 -version "$(VERSION)" -sign "$(MYGO_SIGN)" $(MYGO_NOTARIZE_FLAG)
	@echo "→ $(BIN_DIR)/darwin-arm64/ivec ai.app + DMG"

mygo-windows-amd64: mygo-resources-windows-amd64
	@rm -f $(MAIN_DIR)/rsrc_*.syso
	GOFLAGS=-tags=aic_desktop go tool mygo build -platform windows/amd64 -version "$(VERSION)" -sign "$(MYGO_SIGN)" $(MYGO_NOTARIZE_FLAG) -skip-installer
	@mv -f "$(BIN_DIR)/windows-amd64/ivec ai.exe" "$(BIN_DIR)/windows-amd64/ivec.ai.exe"
	@echo "→ $(BIN_DIR)/windows-amd64/ivec.ai.exe"

mygo-linux-amd64: mygo-resources-linux-amd64
	GOFLAGS=-tags=aic_desktop go tool mygo build -platform linux/amd64 -version "$(VERSION)" -sign "$(MYGO_SIGN)" $(MYGO_NOTARIZE_FLAG)
	@echo "→ $(BIN_DIR)/linux-amd64/ Linux 包"

mygo-all: mygo-darwin-arm64 mygo-windows-amd64 mygo-linux-amd64

cua-sync:
	node build/scripts/sync-cua.mjs

# ==============================================================================
# Docker
# ==============================================================================

docker-build: cli-linux-amd64
	docker build --platform linux/amd64 --build-arg TARGETARCH=amd64 \
		-t $(DOCKER_IMAGE):$(VERSION) -t $(DOCKER_IMAGE):latest .
	@echo "→ $(DOCKER_IMAGE):$(VERSION) + latest"

docker-build-arm64: cli-linux-arm64
	docker build --platform linux/arm64 --build-arg TARGETARCH=arm64 \
		-t $(DOCKER_IMAGE):$(VERSION)-arm64 -t $(DOCKER_IMAGE):latest .
	@echo "→ $(DOCKER_IMAGE):$(VERSION)-arm64 + latest"

docker-push:
	docker push $(DOCKER_IMAGE):$(VERSION)
	docker push $(DOCKER_IMAGE):latest

run-docker-test:
	@case $$(uname -m) in \
		x86_64) make docker-build ;; \
		arm64|aarch64) make docker-build-arm64 ;; \
	esac
	docker run --rm --env-file .env $(DOCKER_IMAGE):latest

# ==============================================================================
# Release / Clean
# ==============================================================================

release: cli-all skill-bin-all mygo-all
	@set -e; cd $(BIN_DIR); \
	for f in ivec-ai-*-arm64.dmg; do if [ -e "$$f" ]; then mv "$$f" ivec-ai-darwin-arm64.dmg; fi; done; \
	for f in ivec-ai_*_amd64.deb; do if [ -e "$$f" ]; then mv "$$f" ivec-ai-linux-amd64.deb; fi; done; \
	for f in ivec-ai-*-x86_64.rpm; do if [ -e "$$f" ]; then mv "$$f" ivec-ai-linux-amd64.rpm; fi; done; \
	for f in ivec-ai-*-linux-amd64.tar.gz; do if [ -e "$$f" ]; then mv "$$f" ivec-ai-linux-amd64.tar.gz; fi; done
	gh release create $(VERSION) --title "$(VERSION)" --generate-notes \
		$(BIN_DIR)/aic-cli-* \
		$(BIN_DIR)/darwin-arm64/ivec-ai-darwin-arm64.dmg $(BIN_DIR)/windows-amd64/ivec.ai.exe \
		$(BIN_DIR)/linux-amd64/ivec-ai-linux-amd64.tar.gz \
		$(BIN_DIR)/linux-amd64/ivec-ai-linux-amd64.deb $(BIN_DIR)/linux-amd64/ivec-ai-linux-amd64.rpm
	@echo "→ GitHub release $(VERSION) created"

clean:
	rm -rf $(BIN_DIR)
	rm -f $(MAIN_DIR)/rsrc_windows_*.syso
	@echo "cleaned $(BIN_DIR)/"

help:
	@echo "Usage:"
	@echo "  make                         CLI for current platform"
	@echo "  make cli-all                 CLI for all supported platforms"
	@echo "  make mygo-darwin-arm64       macOS .app + DMG（本地 ad-hoc；CI 可签名公证）"
	@echo "  make mygo-windows-amd64      Windows 纯 GUI 单 exe"
	@echo "  make mygo-linux-amd64        Linux tar.gz / deb / rpm"
	@echo "  make skill-bin-all           预装包设备程序（Desktop 内嵌用）"
	@echo "  make docker-build            build docker image ($(DOCKER_IMAGE):$(VERSION))"
	@echo "  make release                 构建并创建 GitHub Release"
	@echo "  make clean                   remove $(BIN_DIR)/"
