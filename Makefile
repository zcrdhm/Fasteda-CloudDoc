.PHONY: build build-web build-tray build-tray-all install-tray test run doctor package office-runtime

export GOPROXY ?= https://goproxy.cn,direct

build-web:
	./apps/web/build.sh

# 内置 Office 编辑器运行时（OnlyOffice WASM，约 200MB）。只需获取一次；已存在则跳过。
office-runtime:
	./packaging/office/fetch-runtime.sh

build: build-web office-runtime
	mkdir -p dist services/platform-core/bin
	cd services/platform-core && go build -buildvcs=false -o ../../dist/fasteda-drive ./cmd/fasteda-drive
	cp dist/fasteda-drive services/platform-core/bin/fasteda-drive
	mkdir -p data/web && cp -a apps/web/dist/. data/web/

# The tray client is pure Go on Linux/Windows (StatusNotifierItem over D-Bus / Win32), no cgo needed.
build-tray:
	mkdir -p bin dist
	cd services/platform-core && CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w" -o ../../bin/fasteda-tray ./cmd/fasteda-tray
	cp bin/fasteda-tray dist/fasteda-tray
	# 网页「同步客户端」下载入口从 data/clients 读取（或 FASTEDA_CLIENT_DIR）
	mkdir -p data/clients && cp bin/fasteda-tray data/clients/fasteda-tray-linux-$$(go env GOARCH)

# Cross-compiled clients. Windows is compile-checked only (not run in CI here); macOS needs cgo, so it must be
# built on a Mac: `make build-tray` there (CGO_ENABLED=1 GOOS=darwin).
build-tray-all: build-tray
	cd services/platform-core && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w -H=windowsgui" -o ../../dist/fasteda-tray-windows-amd64.exe ./cmd/fasteda-tray
	cp dist/fasteda-tray-windows-amd64.exe data/clients/fasteda-tray-windows-amd64.exe
	cd services/platform-core && GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w" -o ../../dist/fasteda-tray-linux-arm64 ./cmd/fasteda-tray
	cp dist/fasteda-tray-linux-arm64 data/clients/fasteda-tray-linux-arm64
	@if [ "$$(go env GOARCH)" != "amd64" ]; then cd services/platform-core && GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w" -o ../../data/clients/fasteda-tray-linux-amd64 ./cmd/fasteda-tray; fi

install-tray: build-tray
	chmod +x packaging/install-tray.sh
	./packaging/install-tray.sh

test:
	cd services/platform-core && go test ./... -count=1 -timeout 120s

PORT ?= 18088
run: build
	FASTEDA_DATA_DIR=$(CURDIR)/data \
	FASTEDA_DATABASE_URL=sqlite://$(CURDIR)/data/fasteda.db \
	FASTEDA_PUBLIC_URL=http://127.0.0.1:$(PORT) \
	FASTEDA_LISTEN=127.0.0.1:$(PORT) \
	./dist/fasteda-drive serve

doctor: build
	FASTEDA_DATA_DIR=$(CURDIR)/data \
	FASTEDA_DATABASE_URL=sqlite://$(CURDIR)/data/fasteda.db \
	./dist/fasteda-drive doctor

package:
	chmod +x packaging/package.sh packaging/sfx-stub.sh packaging/install.sh packaging/uninstall.sh 2>/dev/null || true
	./packaging/package.sh

package-lite:
	chmod +x packaging/package.sh packaging/sfx-stub.sh
	./packaging/package.sh --lite
