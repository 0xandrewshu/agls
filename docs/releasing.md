# Installing and releasing agls

agls ships as GitHub releases on `0xandrewshu/agls`. What users fetch is in
`utils/release/external/`, so moving a file there breaks their install command.

| File | Does |
| --- | --- |
| `bin/release_cli.sh` | cuts a release: tags `main` and pushes the tag |
| `.github/workflows/release.yml` | on a `vX.Y.Z` tag: tests, builds, attests the files and publishes; a `vX.Y.Z-rc.N` tag (or alpha, beta, dev) publishes a prerelease |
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
... | AGLS_RC_REPO=OWNER/NAME AGLS_VERSION=v0.2.0-rc.1 sh   # a prerelease from another repository
```

`AGLS_RC_REPO` names the repository an alpha, beta or rc `AGLS_VERSION` comes from, and
`AGLS_DEV_REPO` a dev one's. They need an `install.sh` that has them, which the public releases have
only from the first release after they were added. Every `install.sh` takes `AGLS_REPO` and a token
instead:

```sh
curl -fsSL https://github.com/0xandrewshu/agls/releases/latest/download/install.sh |
  GH_TOKEN=$(gh auth token) AGLS_REPO=OWNER/NAME AGLS_VERSION=v0.2.0-rc.1 sh
```
 A release, and the latest, still come only from `AGLS_REPO`. Such a
repository is asked with a token from the first request: `GH_TOKEN`, `GITHUB_TOKEN`, then
`gh auth token`; the script stops with "run 'gh auth login'" when there's none.

## Cut a release

```sh
bin/release_cli.sh                  # suggests the next minor version, or v0.1.0 first
bin/release_cli.sh v0.1.1           # a given version, higher than the last
bin/release_cli.sh v0.1.1 --yes     # headless: publishes without asking
bin/release_cli.sh --wait           # also watches until it's published
```

It tags the tip of `origin/main`, whatever you have checked out, needs `gh` logged
in, and asks before it pushes the tag, which is what publishes the release. It stops if the
version isn't higher than the last release, or `main` has no commits since then.

In the private repository (it has `utils/public/PRIVATE`) only prereleases can be tagged: a plain
version is made in the public one, from a copy of an rc (`utils/public/README.md`).

### Prereleases

A prerelease puts a build on the machines you choose, while the others stay on the last release:

| Version | For |
| --- | --- |
| `vX.Y.Z-dev.N` | An internal build, also of a branch that isn't merged, made only in the private repository. Numbered by itself, so one can also come after an alpha or an rc |
| `vX.Y.Z-alpha.N` | Early: things are missing or will change |
| `vX.Y.Z-beta.N` | Complete, and needs trying out |
| `vX.Y.Z-rc.N` | Released as `vX.Y.Z` unless a problem turns up; the only kind `copy_release.sh` copies to the public repository |

```sh
bin/release_cli.sh v0.2.0-rc.1 --yes                  # from main
bin/release_cli.sh v0.2.0-dev.1 --branch feat/x --yes # a dev build of a pushed branch
agls update --version v0.2.0-rc.1                     # on the machine that should have it
agls update --version v0.1.0                          # and back
```

- **Order:** dev, alpha, beta, rc, then `vX.Y.Z`. N starts at 1. The script refuses a step back,
  such as an alpha after a beta, and any prerelease of a version that's out.
- **New commits:** each needs commits since the last one of its stage; going on to the next stage,
  or to `vX.Y.Z`, can be on the same commit.
- **A dev build's branch** is taken as it is on `origin`, so push it first. It must have the last
  release in it: rebase an old one onto `main` first. Every other version comes from `main`.
- **No agls installs one by itself.** A machine follows them with `channel = "rc"` (or `"dev"`) under
  `[update]` in its config file, and `rc_repo` (or `dev_repo`) to read them from the private
  repository they're cut in: `agls update` then installs the newest, and goes on to the next release
  ([reference](reference.md#channels)). A new machine gets one with the public `install.sh` and
  `AGLS_RC_REPO` (above).
