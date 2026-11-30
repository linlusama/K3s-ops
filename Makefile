PROJECT_ROOT := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))
BACKEND_DIR := $(PROJECT_ROOT)/backend
FRONTEND_DIR := $(PROJECT_ROOT)/frontend
CONFIG_DIR ?= $(PROJECT_ROOT)/config
GOARCH ?= amd64

.PHONY: help init-config passwd dev-backend dev-frontend test build-frontend embed-frontend build build-linux clean

help:
	@echo "make passwd         初始化配置并交互式创建管理员"
	@echo "make dev-backend    启动 API（KUBECONFIG / K3SOPS_KUBE_CONTEXT）"
	@echo "make dev-frontend   启动 Vite 开发页面"
	@echo "make test           Go 与前端测试"
	@echo "make build          为当前系统构建内嵌前端的服务及账号工具"
	@echo "make build-linux    交叉编译 Linux（GOARCH=amd64 或 arm64）"

init-config:
	umask 077 && mkdir -p "$(CONFIG_DIR)" && \
		for name in environments.seed servicecatalog; do \
			test -e "$(CONFIG_DIR)/$$name.yaml" || cp "$(PROJECT_ROOT)/config/$$name.example.yaml" "$(CONFIG_DIR)/$$name.yaml" || exit 1; \
		done

passwd: init-config
	cd "$(BACKEND_DIR)" && go run ./cmd/passwd -out "$(CONFIG_DIR)/accounts.yaml"

dev-backend:
	cd "$(BACKEND_DIR)" && K3SOPS_CONFIG_DIR="$(CONFIG_DIR)" go run ./cmd/server

dev-frontend:
	cd "$(FRONTEND_DIR)" && npm run dev

test:
	cd "$(BACKEND_DIR)" && go test ./...
	cd "$(FRONTEND_DIR)" && npm ci --no-audit --no-fund && npm test

build-frontend:
	cd "$(FRONTEND_DIR)" && npm ci --no-audit --no-fund && npm run build

embed-frontend: build-frontend
	find "$(BACKEND_DIR)/internal/webfs/web" -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf {} +
	cp -R "$(FRONTEND_DIR)/dist/." "$(BACKEND_DIR)/internal/webfs/web/"

build: embed-frontend
	cd "$(BACKEND_DIR)" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/k3s-ops-server ./cmd/server
	cd "$(BACKEND_DIR)" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/k3s-ops-passwd ./cmd/passwd

build-linux: embed-frontend
	cd "$(BACKEND_DIR)" && CGO_ENABLED=0 GOOS=linux GOARCH="$(GOARCH)" go build -trimpath -ldflags "-s -w" -o bin/linux-$(GOARCH)/k3s-ops-server ./cmd/server
	cd "$(BACKEND_DIR)" && CGO_ENABLED=0 GOOS=linux GOARCH="$(GOARCH)" go build -trimpath -ldflags "-s -w" -o bin/linux-$(GOARCH)/k3s-ops-passwd ./cmd/passwd

clean:
	rm -rf "$(FRONTEND_DIR)/dist" "$(BACKEND_DIR)/bin"
	find "$(BACKEND_DIR)/internal/webfs/web" -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf {} +
