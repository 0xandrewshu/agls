GOLANGCI_LINT_VERSION := v2.15.0
GITLEAKS_VERSION := v8.30.1

.PHONY: build test lint tools hooks

build:
	go build -o agls .

test:
	go test ./...

# Lint the whole codebase (.golangci.yml). The pre-push hook lints only the lines a push changes.
lint:
	golangci-lint run ./...

# The tools the git hooks need.
tools:
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	go install github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION)

# Point git at the committed hooks in utils/git_hooks (see its README).
hooks:
	git config core.hooksPath utils/git_hooks
