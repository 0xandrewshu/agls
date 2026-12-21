#!/bin/sh
# Install agls from its GitHub releases into ~/.local/bin, or update it there.
#
#   curl -fsSL https://github.com/0xandrewshu/agls/releases/latest/download/install.sh | sh
#
# No login or token is needed. Settings, all optional (put them after the pipe: `| AGLS_VERSION=… sh`):
#   AGLS_VERSION       the release to install, such as v0.1.0 or v0.2.0-rc.1 (default: the latest)
#   AGLS_INSTALL_DIR   where to put agls (default: ~/.local/bin)
#   AGLS_REPO          OWNER/NAME of another repository to install from (default: 0xandrewshu/agls)
#   AGLS_RC_REPO       OWNER/NAME that an alpha, beta or rc AGLS_VERSION comes from, such as a private
#                      repository (default: AGLS_REPO). It's asked with a token from the first request
#   AGLS_DEV_REPO      the same, for a dev AGLS_VERSION. A release (vX.Y.Z) comes only from AGLS_REPO
#   GH_TOKEN, GITHUB_TOKEN   a token for GitHub's rate limit, or to read a private repository. It is
#                            sent only to https://api.github.com, never to another address. For
#                            AGLS_RC_REPO or AGLS_DEV_REPO, without one, `gh auth token` is used.
#
# See docs/releasing.md.
set -eu

REPO=${AGLS_REPO:-0xandrewshu/agls}
API_BASE=${GITHUB_API_URL:-https://api.github.com}
# The repository AGLS_VERSION comes from: REPO for a release or the latest, else the one named for its kind.
FROM=$REPO
case "${AGLS_VERSION:-}" in
  *-dev.*) FROM=${AGLS_DEV_REPO:-$REPO} ;;
  *-alpha.* | *-beta.* | *-rc.*) FROM=${AGLS_RC_REPO:-$REPO} ;;
esac
API="$API_BASE/repos/$FROM/releases"

die() {
  echo "install agls: $*" >&2
  exit 1
}

# fetch <accept> <url> <file>: the token goes to curl on stdin, so it's never in `ps`. curl drops
# the header when GitHub redirects a download to its storage host.
fetch() {
  auth=
  # GITHUB_API_URL can point anywhere, so the token only goes to GitHub itself.
  [ -z "$token" ] || [ "$API_BASE" != https://api.github.com ] || auth="header = \"Authorization: Bearer $token\""
  printf '%s\n' "$auth" | curl -fsSL --retry 3 -K - -H "Accept: $1" -o "$3" "$2"
}

# asset <name>: download a release asset to $tmp/<name>. Assets are fetched by ID, which works for
# a private repository too, so this finds the ID in the release's JSON: an asset's "url" comes just before its "name".
asset() {
  id=$(tr ',{}' '[\n*]' <"$tmp/release.json" | awk -v want="$1" '
    /^ *"url": *"[^"]*\/releases\/assets\/[0-9]+"/ { id = $0; sub(/" *$/, "", id); sub(/.*\//, "", id) }
    /^ *"name": *"/ { n = $0; sub(/^ *"name": *"/, "", n); sub(/" *$/, "", n); if (n == want && id != "") { print id; exit } }')
  [ -n "$id" ] || die "release $tag has no $1"
  fetch application/octet-stream "$API/assets/$id" "$tmp/$1" || die "can't download $1"
}

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1
}

# Everything runs from main, called on the last line, so a download cut short runs nothing.
main() {
  command -v curl >/dev/null 2>&1 || die "needs curl"
  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) die "no build for $(uname -s)" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "no build for $(uname -m)" ;;
  esac

  token=${GH_TOKEN:-${GITHUB_TOKEN:-}}
  # These go into a URL path, so they have to look like what they should be.
  for repo in "$REPO" "$FROM"; do
    case "$repo" in
      */*/* | */ | /* | -* | .* | *..* | */. | *[!A-Za-z0-9._/-]* | '') die "a repository must look like OWNER/NAME, not '$repo'" ;;
      */*) ;;
      *) die "a repository must look like OWNER/NAME, not '$repo'" ;;
    esac
  done
  case "${AGLS_VERSION:-}" in
    '' | v[0-9]*.[0-9]*.[0-9]* | [0-9]*.[0-9]*.[0-9]*)
      case "${AGLS_VERSION:-}" in *..* | *[!A-Za-z0-9.-]*) die "AGLS_VERSION must look like v1.2.3, not '$AGLS_VERSION'" ;; esac ;;
    *) die "AGLS_VERSION must look like v1.2.3, not '$AGLS_VERSION'" ;;
  esac
  # Another repository, such as a private one, answers 404 without a token, so it gets one from the start.
  if [ "$(printf '%s' "$FROM" | tr '[:upper:]' '[:lower:]')" != "$(printf '%s' "$REPO" | tr '[:upper:]' '[:lower:]')" ]; then
    if [ -z "$token" ] && [ "$API_BASE" = https://api.github.com ] && command -v gh >/dev/null 2>&1; then
      token=$(env -u GH_TOKEN -u GITHUB_TOKEN gh auth token 2>/dev/null </dev/null) || token=
    fi
    [ -n "$token" ] || die "$FROM is read with a token, and none was found: run 'gh auth login', or set GH_TOKEN"
  fi

  tmp=$(mktemp -d)
  new=
  trap 'rm -rf "$tmp"; [ -z "$new" ] || rm -f "$new"' EXIT
  trap 'exit 1' HUP INT TERM

  release=latest
  [ -z "${AGLS_VERSION:-}" ] || release="tags/v${AGLS_VERSION#v}"
  fetch application/vnd.github+json "$API/$release" "$tmp/release.json" ||
    die "can't read release ${AGLS_VERSION:-latest} of $FROM. A 404 means there's no such release, or the repository is private and needs a token that can read it in GH_TOKEN"
  tag=$(tr ',{}' '[\n*]' <"$tmp/release.json" | sed -n 's/^ *"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)
  [ -n "$tag" ] || die "can't find the version in GitHub's answer"

  archive=agls_${os}_${arch}.tar.gz
  asset checksums.txt
  asset "$archive"
  want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
  got=$(sha256 "$tmp/$archive")
  [ -n "$want" ] && [ "$want" = "$got" ] || die "checksum mismatch for $archive: want ${want:-(none listed)}, got $got"
  tar -xzf "$tmp/$archive" -C "$tmp" agls

  # Written beside the old agls, then renamed over it: a running agls keeps its file, and a failure
  # leaves the old one in place.
  dir=${AGLS_INSTALL_DIR:-$HOME/.local/bin}
  mkdir -p "$dir"
  new=$(mktemp "$dir/.agls.XXXXXX")
  cat "$tmp/agls" >"$new"
  chmod 755 "$new"
  mv -f "$new" "$dir/agls"
  new=
  echo "Installed agls $tag to $dir/agls"

  found=$(command -v agls || true)
  if [ -z "$found" ]; then
    echo "$dir isn't on your PATH. Add it in your shell profile: export PATH=\"$dir:\$PATH\""
  elif ! [ "$found" -ef "$dir/agls" ]; then
    echo "Warning: your PATH finds another agls first: $found"
  fi
}

main "$@"
