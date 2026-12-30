SHELL := /bin/bash
GO := $(CURDIR)/.tools/go/bin/go
export GOTOOLCHAIN := local
export CGO_ENABLED := 0
export GOCACHE := $(CURDIR)/.cache/go-build
export GOMODCACHE := $(CURDIR)/.cache/go-mod

.PHONY: setup build check test rootfs integration integration-m0 integration-m1 integration-m2 integration-m3 integration-m4 smoke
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

integration: integration-m0 integration-m1 integration-m2 integration-m3 integration-m4

integration-m0: build
	test -n "$(CGROUP_PARENT)" || { echo 'CGROUP_PARENT must name the provisioned project subtree' >&2; exit 2; }
	sudo -n timeout --signal=KILL 180s python3 tests/integration/m0.py --cgroup-parent "$(CGROUP_PARENT)"

integration-m1: build
	"$(GO)" vet -tags integration ./internal/bootstrap
	"$(GO)" test -c -tags integration -o bin/m1.test ./internal/bootstrap
	sudo -n timeout --signal=KILL 180s python3 tests/integration/m1.py

integration-m2: build
	"$(GO)" vet -tags integration ./internal/bootstrap ./internal/rootfs
	"$(GO)" test -c -tags integration -o bin/m2.test ./internal/bootstrap
	sudo -n timeout --signal=KILL 180s python3 tests/integration/m2.py

integration-m3: build
	"$(GO)" vet -tags integration ./internal/bootstrap
	"$(GO)" test -c -tags integration -o bin/m3.test ./internal/bootstrap
	sudo -n timeout --signal=KILL 180s python3 tests/integration/m3.py

integration-m4: build
	sudo -n timeout --signal=KILL 180s python3 tests/integration/m4.py

smoke:
	bash scripts/smoke.sh "$(CGROUP_PARENT)"
