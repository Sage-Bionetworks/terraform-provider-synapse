# Keep in sync with the golangci-lint version in .github/workflows/test.yml.
# `make lint` runs this exact version with `go run`, so nothing needs to be
# installed (it needs a newer Go than the module, which Go fetches itself).
GOLANGCI_LINT_VERSION ?= v2.16.0

default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run

generate:
	cd tools; go generate ./...

fmt:
	gofmt -s -w -e .

# Every test that needs no Synapse account. The resource tests run the
# Terraform CLI against an in-memory fake Synapse.
test:
	go test -v -timeout=10m ./...

# Fix what can be fixed (formatting, generated docs), then run what CI runs:
# build, lint and the tests. Run it before every push.
check: fmt generate build lint
	go test -timeout=10m ./...
	@git diff --quiet -- docs examples || \
		echo "make check: docs/ or examples/ changed; commit them with your change."

# Live tests create real Synapse objects. They run against staging unless
# SYNAPSE_STAGING=0 is set.
testacc:
	TF_ACC=1 SYNAPSE_STAGING=$${SYNAPSE_STAGING:-1} go test -v -timeout 120m ./...

.PHONY: fmt lint test testacc build install generate check
