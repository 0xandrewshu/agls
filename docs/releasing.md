# Installing and releasing agls

agls ships as GitHub releases on `0xandrewshu/agls`. What users fetch is in
`utils/release/external/`, so moving a file there breaks their install command.

| File | Does |
| --- | --- |
| `bin/release_cli.sh` | cuts a release: tags `main` and pushes the tag |
| `.github/workflows/release.yml` | on a `vX.Y.Z` tag: tests, builds, attests the files and publishes; a `vX.Y.Z-rc.N` tag publishes a prerelease |
| `utils/release/internal/release-build.sh` | builds the archives: linux and darwin, amd64 and arm64 |
| `utils/release/external/install.sh` | downloads a release, checks its SHA-256 and installs it; also built into `agls update`, and attached to each release, which is where the README's install command fetches it |

## Install options

The command is in the [README](../README.md#install). A public repo needs no token.
To try a release in a private repository, a token that can read it goes in
`GH_TOKEN` (for example `GH_TOKEN=$(gh auth token)`), and the installer sends it to
curl on stdin (`-K -`) so that other users of the machine can't read it from the
process list.

Settings go after the pipe:

```sh
... | AGLS_VERSION=v0.1.0 sh                  # a given release, not the latest
... | AGLS_INSTALL_DIR="$HOME/bin" sh         # somewhere else
... | AGLS_REPO=OWNER/NAME sh                 # another repository's releases, such as a private test copy
```

## Cut a release

```sh
bin/release_cli.sh           # suggests the next minor version, or v0.1.0 first
bin/release_cli.sh v0.1.1    # a given version, higher than the last
bin/release_cli.sh --wait    # also watches until it's published
```

It tags the tip of `origin/main`, whatever you have checked out, needs `gh` logged
in, and asks before it pushes the tag, which is what publishes the release.
