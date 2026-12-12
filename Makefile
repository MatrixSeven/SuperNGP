VERSION ?= v0.0.0-dev
BUILDDIR ?= bin
GO ?= go
NPM ?= npm

.PHONY: build web test release

build: web
	mkdir -p "$(BUILDDIR)"
	CGO_ENABLED=0 $(GO) build -tags webui -trimpath -ldflags '-X main.version=$(VERSION)' -o "$(BUILDDIR)/master" ./cmd/master
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '-X main.version=$(VERSION)' -o "$(BUILDDIR)/worker" ./cmd/worker
	cp "$(BUILDDIR)/worker" "$(BUILDDIR)/worker-$$($(GO) env GOOS)-$$($(GO) env GOARCH)"

web:
	$(NPM) --prefix web ci --no-audit --no-fund
	$(NPM) --prefix web test
	$(NPM) --prefix web run build

test:
	$(GO) test ./...
	$(NPM) --prefix web test
	$(NPM) --prefix web run build
	python3 scripts/console_test.py

release: web
	GO="$(GO)" VERSION="$(VERSION)" BUILDDIR="$(BUILDDIR)" bash scripts/package.sh
