# Lambda — Toolchain Manager
# 常用目标：make help / fmt / vet / test / verify / build / build-cli / build-gui / bindings / icons / syso / clean

SHELL := /bin/sh

GO ?= go
NODE ?= node
PYTHON ?= $(shell command -v python3 >/dev/null 2>&1 && echo python3 || echo python)
WAILS3 ?= wails3

VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

BIN_DIR ?= build/bin
CLI_NAME := lambda
GUI_NAME := lambda-gui

# 最小化发布构建参数：-trimpath 与 -s -w。
LDFLAGS_COMMON := -s -w
VERSION_LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.buildDate=$(BUILD_DATE)
CLI_LDFLAGS := $(LDFLAGS_COMMON) $(VERSION_LDFLAGS)
GUI_LDFLAGS := $(LDFLAGS_COMMON) $(VERSION_LDFLAGS)

UNAME_S := $(shell uname -s 2>/dev/null || echo unknown)
ifeq ($(OS),Windows_NT)
  EXT := .exe
  GUI_LDFLAGS += -H windowsgui
else ifeq ($(UNAME_S),MINGW64_NT)
  EXT := .exe
  GUI_LDFLAGS += -H windowsgui
else ifeq ($(UNAME_S),MINGW32_NT)
  EXT := .exe
  GUI_LDFLAGS += -H windowsgui
else
  EXT :=
endif

# Linux 默认使用纯 Go（purego）后端构建 GUI，避免依赖 GTK 开发头文件；
# 如需使用 cgo 后端：make build-gui GUI_TAGS=production GUI_CGO=1
ifeq ($(UNAME_S),Linux)
  GUI_TAGS ?= production,purego,gtk3
  GUI_CGO ?= 0
  # Linux 上对 ./... 运行 vet/test 时同样需要 purego 标签，避免 pkg-config 查找 GTK 开发头文件。
  TEST_TAGS := -tags "production,purego,gtk3"
  TEST_CGO := CGO_ENABLED=0
else
  GUI_TAGS ?= production
  GUI_CGO ?=
  TEST_TAGS :=
  TEST_CGO :=
endif

SYSO_ICON := build/windows/icon.ico
SYSO_MANIFEST := build/windows/wails.exe.manifest
SYSO_INFO := build/windows/info.json

.PHONY: help fmt fmt-check vet test test-js verify build build-cli build-gui bindings icons syso run-cli run-gui release-notes release-check clean

help:
	@echo "Lambda 构建目标："
	@echo "  make fmt           格式化 Go 代码 (gofmt -w)"
	@echo "  make fmt-check     检查 Go 代码格式"
	@echo "  make vet           运行 go vet ./..."
	@echo "  make test          运行 go test ./..."
	@echo "  make test-js       运行前端 JS 单元测试 (node --test，可选)"
	@echo "  make verify        fmt-check + vet + test"
	@echo "  make build         构建 CLI 与 GUI 到 $(BIN_DIR)"
	@echo "  make build-cli     仅构建 CLI (最小化参数)"
	@echo "  make build-gui     仅构建桌面端 (生产标签，最小化参数)"
	@echo "  make bindings      重新生成 Wails JS 绑定到 frontend/dist/bindings"
	@echo "  make icons         从 icon/lambda-256.png 同步全部图标并重新生成 syso (需要 Pillow + wails3)"
	@echo "  make syso          重新生成 Windows 图标/清单/版本资源 (需要 wails3)"
	@echo "  make run-cli ARGS='scan'   运行 CLI"
	@echo "  make run-gui       以生产模式运行桌面端"
	@echo "  make release-notes VERSION=v0.1.0   预览 Release 说明"
	@echo "  make release-check VERSION=v0.1.0   检查发布元数据遗漏（省略 VERSION 自动取 CHANGELOG 最新版本）"
	@echo "  make clean         清理构建产物"
	@echo ""
	@echo "变量：VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_DATE=$(BUILD_DATE)"
	@echo "      GUI_TAGS=$(GUI_TAGS) GUI_CGO=$(GUI_CGO)"

fmt:
	$(GO) fmt ./...
	gofmt -w cmd internal frontend

fmt-check:
	@files=$$(gofmt -l cmd internal frontend); \
	if [ -n "$$files" ]; then \
		echo "以下文件未通过 gofmt:"; echo "$$files"; exit 1; \
	fi

vet:
	$(TEST_CGO) $(GO) vet $(TEST_TAGS) ./...

test:
	$(TEST_CGO) $(GO) test $(TEST_TAGS) ./...

test-js:
	$(NODE) --test "frontend/tests/*.test.js"

verify: fmt-check vet test

build: build-cli build-gui

build-cli:
	@mkdir -p $(BIN_DIR)
	$(GO) build -trimpath -ldflags "$(CLI_LDFLAGS)" -o $(BIN_DIR)/$(CLI_NAME)$(EXT) ./cmd/lambda

build-gui:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=$(GUI_CGO) $(GO) build -tags "$(GUI_TAGS)" -trimpath -ldflags "$(GUI_LDFLAGS)" -o $(BIN_DIR)/$(GUI_NAME)$(EXT) ./cmd/lambda-gui

bindings:
	$(WAILS3) generate bindings -b -clean -d frontend/dist/bindings ./cmd/lambda-gui

icons:
	$(PYTHON) scripts/sync-icons.py
	$(MAKE) syso

syso:
	$(WAILS3) generate syso -arch amd64 -icon $(SYSO_ICON) -manifest $(SYSO_MANIFEST) -info $(SYSO_INFO) -out cmd/lambda-gui/wails_windows_amd64.syso
	$(WAILS3) generate syso -arch arm64 -icon $(SYSO_ICON) -manifest $(SYSO_MANIFEST) -info $(SYSO_INFO) -out cmd/lambda-gui/wails_windows_arm64.syso

run-cli:
	$(GO) run ./cmd/lambda $(ARGS)

run-gui:
	CGO_ENABLED=$(GUI_CGO) $(GO) run -tags "$(GUI_TAGS)" ./cmd/lambda-gui

release-notes:
	sh scripts/release-notes.sh "$(VERSION)"

release-check:
	sh scripts/check-release.sh "$(VERSION)"

clean:
	rm -rf $(BIN_DIR) release
