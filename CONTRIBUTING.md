# Contributing

Issues are welcome: a bug report, a question, or an agent or platform that agls gets wrong. Say
what you ran, what you expected and what happened, and remove anything private (host names,
paths, transcript text) first.

Pull requests are accepted from collaborators for now. If you'd like to change something, open an
issue first so we can agree on it.

To work on agls you need Go (the version in `go.mod`):

```sh
make build   # ./agls
make test    # go test ./...
make tools   # golangci-lint and gitleaks, at pinned versions
make hooks   # run the checks in utils/git_hooks before each commit and push
make lint
```

Before sending a change, run `make test` and `make lint`. Use only the standard library and the
dependencies already in `go.mod` unless the change needs another, and say why. Its license must be
permissive (MIT, BSD, Apache-2.0 or ISC). Keep tests free of real host names, paths and transcripts.

By contributing you agree that your work is under the MIT license in `LICENSE`.
