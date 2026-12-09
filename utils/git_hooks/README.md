# Git hooks

Committed copies of the repo's git hooks. Git runs them from here once the clone
points at this folder:

```sh
make tools   # golangci-lint and gitleaks at pinned versions
make hooks   # git config core.hooksPath utils/git_hooks
```

The setting lives in the shared `.git/config`, so every worktree of the clone uses
it. To undo it: `git config --unset core.hooksPath`.

Skip some checks with `SKIP=<check>,<check>` (the names in the hook's output), or
all of them with `--no-verify`. A missing tool fails its check.

## pre-commit: fast checks on the staged files

| Check | Runs when | What it does |
| --- | --- | --- |
| `size` | any file staged | blocks staged files over 100 KB (`go.sum` exempt) |
| `format` | a `.go` file staged | gofumpt and goimports (`.golangci.yml`); fixes and re-stages fully staged files, only checks ones that also have unstaged edits |
| `secrets` | any file staged | `gitleaks` on the staged diff (`.gitleaks.toml`) |

## pre-push: slower checks, scoped to what the push changes

| Check | Runs when | What it does |
| --- | --- | --- |
| `secrets` | always | `gitleaks` over the pushed commits |
| `golangci-lint` | a `.go` file, `go.mod` or `go.sum` changed | linters, on changed lines only |
| `go-mod-tidy` | same | `go mod tidy -diff` |
| `go-vet` | same | `go vet ./...` |
| `go-test-race` | same | `go test -race ./...` |

Checks other than `secrets` run on the working tree, so uncommitted changes count
too. Nothing in CI repeats these checks; the release workflow runs only `go vet`
and `go test`.
