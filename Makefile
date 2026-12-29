## ─────────────────────────────────────────────────────────────────────────────
##  Hatch — build & release commands
##  Usage: make <target>
## ─────────────────────────────────────────────────────────────────────────────

VERSION   ?= 1.1.0
PLATFORM  := darwin/arm64
WAILS     := $(shell go env GOPATH)/bin/wails
# Backend (Go module + wails.json) lives in src/, frontend in frontend/;
# build artifacts still land in build/bin (wails.json "build:dir": "../build").
BACKEND   := src
APP       := build/bin/Hatch.app
APPLICATIONS_DIR ?= /Applications
DMG       := build/bin/Hatch-$(VERSION)-arm64.dmg
CREATE_DMG := /opt/homebrew/bin/create-dmg

.PHONY: help dev build test release sign dmg install clean

## help — 显示所有可用命令（默认目标）
help:
	@awk 'BEGIN{FS="[ \t]+—[ \t]+"} /^## /{printf "  \033[36m%-14s\033[0m %s\n",$$1,$$2}' $(MAKEFILE_LIST) \
	  | sed 's/^  ## //'

## ─── 开发 ────────────────────────────────────────────────────────────────────

## dev      — 启动热更新开发模式（自动打开窗口）
dev:
	cd $(BACKEND) && CGO_ENABLED=1 $(WAILS) dev

## ─── 测试 ────────────────────────────────────────────────────────────────────

## test     — 运行后端竞态检测和前端单元测试
test:
	cd $(BACKEND) && go test -race ./... -v
	cd frontend && npm test

## test-short — 只显示 PASS/FAIL，不输出详情
test-short:
	cd $(BACKEND) && go test ./...

## ─── 构建 ────────────────────────────────────────────────────────────────────

## build    — 编译 darwin/arm64（增量，不清理旧产物）
build:
	cd $(BACKEND) && CGO_ENABLED=1 $(WAILS) build -platform $(PLATFORM)

## build-clean — 完整重新编译（清理旧产物后再构建）
build-clean:
	cd $(BACKEND) && CGO_ENABLED=1 $(WAILS) build -platform $(PLATFORM) -clean

## ─── 签名 & 打包 ─────────────────────────────────────────────────────────────

## sign     — 对 Hatch.app 做 ad-hoc 自签名（不需要 Apple 开发者账号）
sign: $(APP)
	codesign --force --deep --sign - $(APP)
	codesign --verify --deep --strict $(APP)
	@echo "✓ codesign OK"

## dmg      — 打 DMG 安装包（依赖 sign）
dmg: sign
	@[ -f $(DMG) ] && rm $(DMG) || true
	$(CREATE_DMG) \
	  --volname "Hatch" \
	  --volicon "build/appicon.png" \
	  --window-pos 200 120 \
	  --window-size 600 400 \
	  --icon-size 100 \
	  --icon "Hatch.app" 160 185 \
	  --hide-extension "Hatch.app" \
	  --app-drop-link 440 185 \
	  $(DMG) \
	  $(APP)
	@echo "✓ $(shell ls -lh $(DMG) | awk '{print $$5, $$NF}')"

## release  — 完整发布：build-clean → sign → dmg
release: build-clean sign dmg

## ─── 安装 & 运行 ─────────────────────────────────────────────────────────────

## install  — 验签后安全替换 /Applications 中的 Hatch.app
install:
	@set -eu; \
	src="$(APP)"; dest="$(APPLICATIONS_DIR)/Hatch.app"; \
	stage="$(APPLICATIONS_DIR)/.Hatch.app.new.$$$$"; \
	old="$(APPLICATIONS_DIR)/.Hatch.app.old.$$$$"; \
	lock="$(APPLICATIONS_DIR)/.Hatch.app.install.lock"; \
	if [ ! -d "$$src" ]; then echo "Hatch.app 不存在，请先运行 make build。" >&2; exit 1; fi; \
	if ! codesign --verify --deep --strict "$$src"; then echo "Hatch.app 验签失败，请先运行 make sign。" >&2; exit 1; fi; \
	if ! mkdir "$$lock"; then echo "无法锁定 Hatch.app 安装，请检查目录权限或正在进行的安装。" >&2; exit 1; fi; \
	if [ -e "$$stage" ] || [ -L "$$stage" ] || [ -e "$$old" ] || [ -L "$$old" ]; then \
	  rmdir "$$lock"; echo "Hatch.app 安装暂存路径已存在。" >&2; exit 1; \
	fi; \
	committed=0; \
	cleanup() { \
	  install_rc=$$?; \
	  trap - EXIT; trap '' HUP INT TERM; \
	  if [ "$$committed" -eq 1 ]; then \
	    rm -rf "$$old" || echo "Hatch.app 已安装，旧副本保留在 $$old。" >&2; \
	  elif [ -e "$$old" ] || [ -L "$$old" ]; then \
	    if [ ! -e "$$stage" ] && [ ! -L "$$stage" ] && { [ -e "$$dest" ] || [ -L "$$dest" ]; }; then \
	      mv -h "$$dest" "$$stage" || install_rc=1; \
	    fi; \
	    if [ -e "$$dest" ] || [ -L "$$dest" ] || ! mv -h "$$old" "$$dest"; then \
	      echo "恢复 Hatch.app 失败，原应用保留在 $$old。" >&2; install_rc=1; \
	    fi; \
	  fi; \
	  rm -rf "$$stage" || install_rc=1; \
	  rmdir "$$lock" || install_rc=1; \
	  exit "$$install_rc"; \
	}; \
	trap cleanup EXIT; trap 'exit 1' HUP INT TERM; \
	cp -R "$$src" "$$stage"; \
	xattr -cr "$$stage"; \
	codesign --verify --deep --strict "$$stage"; \
	if [ -e "$$dest" ] || [ -L "$$dest" ]; then mv -h "$$dest" "$$old"; fi; \
	mv -h "$$stage" "$$dest"; \
	committed=1; \
	echo "✓ 已安装到 $$dest"

## open     — 直接运行当前构建的 Hatch.app（绕过 Gatekeeper）
open: $(APP)
	xattr -cr $(APP)
	open $(APP)

## ─── 清理 ────────────────────────────────────────────────────────────────────

## clean    — 删除所有构建产物
clean:
	rm -rf build/bin

## ─────────────────────────────────────────────────────────────────────────────

$(APP): ;
	@echo "Hatch.app not found. Run 'make build' first." && exit 1
