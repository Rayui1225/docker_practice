SHELL := /bin/bash
GO := $(CURDIR)/.tools/go/bin/go
export GOTOOLCHAIN := local
export CGO_ENABLED := 0
export GOCACHE := $(CURDIR)/.cache/go-build
export GOMODCACHE := $(CURDIR)/.cache/go-mod

.PHONY: setup build check test rootfs integration smoke
setup:
	python3 scripts/setup.py

build:
	mkdir -p bin
	"$(GO)" build -trimpath -o bin/gocontainer ./cmd/gocontainer

check:
	test -z "$$('$(CURDIR)/.tools/go/bin/gofmt' -l cmd internal)"
	"$(GO)" vet ./...
	"$(GO)" test ./...
	python3 -m unittest discover -s tests -p 'test_*.py' -v

test: check

rootfs:
	python3 scripts/rootfs.py

integration:
	test -n "$(CGROUP_PARENT)" || { echo 'CGROUP_PARENT must name the provisioned project subtree' >&2; exit 2; }
	sudo -n timeout --signal=KILL 180s python3 tests/integration/m0.py --cgroup-parent "$(CGROUP_PARENT)"

smoke:
	bash scripts/smoke.sh "$(CGROUP_PARENT)"
