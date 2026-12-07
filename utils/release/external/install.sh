#!/bin/sh
# Install aggz from its GitHub releases into ~/.local/bin, or update it there.
#
#   echo "Authorization: Bearer $(gh auth token)" | curl -fsSL -H @- \
#     https://raw.githubusercontent.com/0xandrewshu/agls/main/utils/release/external/install.sh | sh
#
# While the repo is private, downloads need a token that can read it: $GH_TOKEN, else $GITHUB_TOKEN,
# else `gh auth token`. Other settings, all optional (put them after the pipe: `| AGGZ_VERSION=… sh`):
#   AGGZ_VERSION       the release to install, such as v0.1.0 (default: the latest)
#   AGGZ_INSTALL_DIR   where to put aggz (default: ~/.local/bin)
#
# See docs/releasing.md.
set -eu

REPO=0xandrewshu/agls
API="${GITHUB_API_URL:-https://api.github.com}/repos/$REPO/releases"

die() {
  echo "install aggz: $*" >&2
  exit 1
}

# fetch <accept> <url> <file>: the token goes to curl on stdin, so it's never in `ps`. curl drops
# the header when GitHub redirects a download to its storage host.
fetch() {
  auth=
  [ -z "$token" ] || auth="header = \"Authorization: Bearer $token\""
  printf '%s\n' "$auth" | curl -fsSL --retry 3 -K - -H "Accept: $1" -o "$3" "$2"
}

# asset <name>: download a release asset to $tmp/<name>. Private assets are only served by ID, so
# this finds the ID in the release's JSON: an asset's "url" comes just before its "name".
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
  if [ -z "$token" ] && command -v gh >/dev/null 2>&1; then
    token=$(gh auth token 2>/dev/null </dev/null) || token=
  fi

  tmp=$(mktemp -d)
  new=
  trap 'rm -rf "$tmp"; [ -z "$new" ] || rm -f "$new"' EXIT
  trap 'exit 1' HUP INT TERM

  release=latest
  [ -z "${AGGZ_VERSION:-}" ] || release="tags/v${AGGZ_VERSION#v}"
  fetch application/vnd.github+json "$API/$release" "$tmp/release.json" ||
    die "can't read release ${AGGZ_VERSION:-latest} of $REPO. A 404 means there's no such release, or no token that can read the private repo: run 'gh auth login', or set GH_TOKEN"
  tag=$(tr ',{}' '[\n*]' <"$tmp/release.json" | sed -n 's/^ *"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)
  [ -n "$tag" ] || die "can't find the version in GitHub's answer"

  archive=aggz_${os}_${arch}.tar.gz
  asset checksums.txt
  asset "$archive"
  want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
  got=$(sha256 "$tmp/$archive")
  [ -n "$want" ] && [ "$want" = "$got" ] || die "checksum mismatch for $archive: want ${want:-(none listed)}, got $got"
  tar -xzf "$tmp/$archive" -C "$tmp" aggz

  # Written beside the old aggz, then renamed over it: a running aggz keeps its file, and a failure
  # leaves the old one in place.
  dir=${AGGZ_INSTALL_DIR:-$HOME/.local/bin}
  mkdir -p "$dir"
  new=$(mktemp "$dir/.aggz.XXXXXX")
  cat "$tmp/aggz" >"$new"
  chmod 755 "$new"
  mv -f "$new" "$dir/aggz"
  new=
  echo "Installed aggz $tag to $dir/aggz"

  found=$(command -v aggz || true)
  if [ -z "$found" ]; then
    echo "$dir isn't on your PATH. Add it in your shell profile: export PATH=\"$dir:\$PATH\""
  elif ! [ "$found" -ef "$dir/aggz" ]; then
    echo "Warning: your PATH finds another aggz first: $found"
  fi
}

main "$@"
