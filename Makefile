# Copyright 2023 The Rook Authors. All rights reserved.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.


# Required for go-ceph rgw/admin account APIs which are gated behind
# the ceph_preview build tag. Can be removed when go-ceph promotes
# the account API out of preview.
GOFLAGS ?= -tags=ceph_preview

# The one home of the golangci-lint version; CI reads it through
# print-golangci-version.
GOLANGCI_LINT_VERSION ?= v2.16.0
GOLANGCI_LINT := $(CURDIR)/bin/golangci-lint-$(GOLANGCI_LINT_VERSION)

build:
	gofmt -w $(shell find . -type f -name '*.go')
	@echo
	env GOFLAGS="$(GOFLAGS)" GOOS=$(shell go env GOOS) GOARCH=$(shell go env GOARCH) go build -o bin/kubectl-rook-ceph  cmd/main.go

clean:
	@rm -f bin/kubectl-rook-ceph

test:
	@echo "running unit tests"
	go test ./...

.PHONY: lint fmt print-golangci-version
lint: $(GOLANGCI_LINT)
	$(GOLANGCI_LINT) run ./...

fmt: $(GOLANGCI_LINT)
	$(GOLANGCI_LINT) fmt ./...

print-golangci-version:
	@echo $(GOLANGCI_LINT_VERSION)

$(GOLANGCI_LINT):
	curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/$(GOLANGCI_LINT_VERSION)/install.sh | sh -s -- -b $(@D) $(GOLANGCI_LINT_VERSION)
	mv $(@D)/golangci-lint $@

help :
	@echo "build : Create go binary."
	@echo "test  : Runs unit tests"
	@echo "lint  : Runs golangci-lint."
	@echo "fmt   : Formats go sources with golangci-lint."
	@echo "clean : Remove go binary file."

codegen:
	@echo "generating mocks..."
	@go generate ./...
	@echo completed