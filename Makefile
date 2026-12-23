# zedge 构建入口（详见 zdesign/05-工程化与构建规范.md）
#
#   make build      编译 Go 后端 + 前端 npm build
#   make backend    仅 Go 后端（交叉编译：make backend GOOS=linux GOARCH=arm64）
#   make frontend   仅前端 npm ci + npm run build
#   make cross      交叉编译后端（默认 GOOS=linux GOARCH=arm64）
#   make package    打 dist/zedge-<ver>.tar.gz（不含真实配置）
#   make test / vet / dev / clean

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
DIST_DIR := dist/zedge-$(VERSION)
PKG := dist/zedge-$(VERSION).tar.gz
GO ?= go
GOOS ?=
GOARCH ?=
BIN_EXT = $(if $(filter windows,$(GOOS)),.exe,)

.PHONY: all build backend frontend cross package test vet dev clean

all: build

build: backend frontend

backend:
	GOOS=$(GOOS) GOARCH=$(GOARCH) VERSION=$(VERSION) scripts/build.sh

frontend:
	cd frontend && npm ci && npm run build

cross:
	$(MAKE) backend GOOS=$(or $(GOOS),linux) GOARCH=$(or $(GOARCH),arm64)

package: build
	mkdir -p "$(DIST_DIR)"
	cp -a bin/zws-server$(BIN_EXT) "$(DIST_DIR)/" 2>/dev/null || true
	cp -a frontend/dist "$(DIST_DIR)/web"
	cp -a configs/config.example.yaml "$(DIST_DIR)/config.example.yaml"
	cp -a configs/agent.yaml deploy/zedge.service "$(DIST_DIR)/"
	echo "$(VERSION)" > "$(DIST_DIR)/VERSION"
	tar -czf "$(PKG)" -C dist zedge-$(VERSION)
	@echo "发布包: $(PKG)"

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

dev:
	cd frontend && npm run dev

clean:
	rm -rf dist frontend/dist bin/zws-server bin/zws-server.exe
