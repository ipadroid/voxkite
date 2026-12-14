# Voxkite developer entry points. All Go commands run inside ./voxkite.
GO ?= go
MOD := voxkite

.PHONY: all build test test-race vet fmt fmt-check cgo0-check native-test check clean

all: check

build:
	cd $(MOD) && $(GO) build ./...

test:
	cd $(MOD) && $(GO) test ./...

test-race:
	cd $(MOD) && $(GO) test -race ./...

vet:
	cd $(MOD) && $(GO) vet ./...

fmt:
	cd $(MOD) && gofmt -w .

fmt-check:
	@out="$$(cd $(MOD) && gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

# The product must build and test without CGO. Native code is isolated behind
# the "native" build tag.
cgo0-check:
	cd $(MOD) && CGO_ENABLED=0 $(GO) build ./... && CGO_ENABLED=0 $(GO) test ./...

# Native tests need real models. They are never part of `check`.
native-test:
	cd $(MOD) && $(GO) test -tags native ./providers/...
	@if [ -f $(MOD)/experiments/native-smoke/go.mod ]; then \
		cd $(MOD)/experiments/native-smoke && $(GO) test ./...; \
	fi

check: fmt-check vet cgo0-check test-race

clean:
	cd $(MOD) && $(GO) clean ./...
