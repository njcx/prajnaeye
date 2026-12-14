# PrajnaEye Makefile

BINARY      := prajnaeye
PKG         := github.com/njcx/prajnaeye
CMD_DIR     := ./cmd/prajnaeye
BIN         := ./$(BINARY)

# 版本信息（用 git tag 或 commit 注入）
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
COMMIT      ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
BUILD_DATE  ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS     := -s -w \
	-X main.Version=$(VERSION) \
	-X main.Commit=$(COMMIT) \
	-X main.BuildDate=$(BUILD_DATE)

# 默认参数
GO          ?= go
GOFLAGS     ?=
export GOFLAGS

# 跨平台编译目标
PLATFORMS   := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64

.PHONY: all build install run test cover vet fmt lint clean tidy release help

## all: 默认目标 = build
all: build

## build: 编译当前平台二进制到当前目录
build:
	$(GO) build -ldflags '$(LDFLAGS)' -o $(BIN) $(CMD_DIR)
	@echo "✓ built $(BIN)"

## install: 安装到 GOPATH/bin
install:
	$(GO) install -ldflags '$(LDFLAGS)' $(CMD_DIR)
	@echo "✓ installed to $(shell $(GO) env GOPATH)/bin/$(BINARY)"

## run: 编译并直接运行（等价 go run）
run:
	$(GO) run $(CMD_DIR)

## test: 跑全部单测
test:
	$(GO) test ./...

## test-v: 详细跑测试
test-v:
	$(GO) test -v ./...

## cover: 测试 + 覆盖率报告 (coverage.html)
cover:
	$(GO) test -coverprofile=coverage.out ./...
	$(GO) tool cover -html=coverage.out -o coverage.html
	@echo "✓ coverage report: coverage.html"

## vet: go vet
vet:
	$(GO) vet ./...

## fmt: 格式化代码
fmt:
	$(GO) fmt ./...
	@which gofmt > /dev/null && gofmt -s -w . || true

## tidy: 整理 go.mod / go.sum
tidy:
	$(GO) mod tidy

## clean: 删除编译产物
clean:
	@rm -f $(BIN) $(BINARY)-* coverage.out coverage.html
	@echo "✓ cleaned"

## release: 跨平台编译到当前目录 prajnaeye-<os>-<arch>
release:
	@$(foreach p,$(PLATFORMS),\
		$(eval OS := $(word 1,$(subst /, ,$(p)))) \
		$(eval ARCH := $(word 2,$(subst /, ,$(p)))) \
		$(eval OUT := $(BINARY)-$(OS)-$(ARCH)$(if $(filter windows,$(OS)),.exe,)) \
		echo "→ building $(OUT)"; \
		GOOS=$(OS) GOARCH=$(ARCH) $(GO) build -ldflags '$(LDFLAGS)' -o $(OUT) $(CMD_DIR) || exit 1;)
	@echo "✓ all platforms built"

## help: 显示帮助
help:
	@echo "PrajnaEye Makefile"
	@echo ""
	@echo "Usage:"
	@sed -n 's/^## //p' $(MAKEFILE_LIST) | column -t -s ':' | sed 's/^/  make /'
