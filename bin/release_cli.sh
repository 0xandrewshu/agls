#!/usr/bin/env bash
# Cuts an agls release: tags the tip of origin/main and pushes the tag once you confirm, which starts
# release.yml. It returns then; with --wait it watches release.yml build and publish the release.
# See docs/releasing.md.
#
# It never touches your working tree, branches or local tags, so it runs from any checkout. Needs
# `gh`, logged in.
#
# Usage: bin/release_cli.sh [--wait] [vX.Y.Z | vX.Y.Z-rc.N]   (asks for the version if you leave it out)
#
# A -rc.N tag publishes a prerelease. In the private repository (it has utils/public/PRIVATE), only
# those can be tagged: a plain version is made in the public repository, from a copy of a prerelease.
set -euo pipefail

# As release.yml checks it: vX.Y.Z, or vX.Y.Z-rc.N for a prerelease.
VERSION_PATTERN='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
RC_PATTERN='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-rc\.[1-9][0-9]*$'

die() {
  echo "release: $*" >&2
  exit 1
}

# highest: the highest of the vX.Y.Z lines on stdin, or nothing. Other lines are ignored.
highest() {
  { grep -E "$VERSION_PATTERN" || true; } | sed 's/^v//' | sort -t. -k1,1n -k2,2n -k3,3n | sed -n '$s/^/v/p'
}

# next_minor <vX.Y.Z>
next_minor() {
  local major minor
  IFS=. read -r major minor _ <<<"${1#v}"
  echo "v$major.$((minor + 1)).0"
}

# release_run <tag> <sha>: the ID of the tag's release.yml run, or nothing if it hasn't started.
release_run() {
  gh run list --workflow release.yml --event push --branch "$1" --commit "$2" --limit 1 \
    --json databaseId --jq '.[].databaseId'
}

usage() {
  echo "usage: bin/release_cli.sh [--wait] [vX.Y.Z | vX.Y.Z-rc.N]" >&2
  exit 2
}

main() {
  local sha tags latest suggested version='' reply run='' wait=false arg
  for arg in "$@"; do
    case $arg in
      --wait) wait=true ;;
      -* | '') usage ;;
      *)
        [[ -z $version ]] || usage
        version=$arg
        ;;
    esac
  done
  cd "$(dirname "${BASH_SOURCE[0]}")/.."
  command -v gh >/dev/null || die "needs the GitHub CLI, gh"
  # Every gh call below uses the repo the tag is pushed to, not gh's default, which can differ.
  GH_REPO=$(git remote get-url --push origin)
  export GH_REPO

  git fetch --quiet --no-tags origin '+refs/heads/main:refs/remotes/origin/main'
  sha=$(git rev-parse origin/main)

  # The remote's tags, not the local ones, which can be stale or never pushed.
  tags=$(git ls-remote --tags --refs origin)
  latest=$(cut -d/ -f3- <<<"$tags" | highest)
  if [[ -n $latest ]]; then suggested=$(next_minor "$latest"); else suggested=v0.1.0; fi

  echo "Latest release tag: ${latest:-none}"
  if [[ -z $version ]]; then
    read -r -p "New version [$suggested]: " version || die "no version given"
    version=${version:-$suggested}
  fi
  version=v${version#v}
  [[ $version =~ $VERSION_PATTERN || $version =~ $RC_PATTERN ]] || die "$version isn't vX.Y.Z or vX.Y.Z-rc.N, such as $suggested"
  # A prerelease is compared by the version it leads up to.
  local base=${version%%-rc.*}
  if [[ $version == "$base" && -e utils/public/PRIVATE ]]; then
    die "this is the private repository: tag $base-rc.1 here, and make $base in the public one"
  fi
  if [[ -n $latest ]] &&
    [[ $base == "$latest" || $(printf '%s\n' "$latest" "$base" | highest) != "$base" ]]; then
    die "$base isn't higher than $latest"
  fi
  [[ -z $(git ls-remote --tags --refs origin "refs/tags/$version") ]] || die "$version already exists"


  echo
  if [[ -n $latest ]]; then
    git fetch --quiet --no-tags origin "refs/tags/$latest"
    echo "Commits since $latest:"
    git --no-pager log --oneline "FETCH_HEAD..$sha"
  else
    echo "First release, from:"
    git --no-pager log --oneline -1 "$sha"
  fi
  echo
  read -r -p "Publish $version from ${sha:0:7}? [y/N] " reply || reply=''
  if [[ ! $reply =~ ^[Yy]([Ee][Ss])?$ ]]; then
    echo "Nothing pushed."
    exit 1
  fi

  # Straight to the remote, so a failed push leaves no local tag behind. --no-follow-tags: with
  # push.followTags set, git would also push (and so release) other local tags.
  git push --no-follow-tags origin "$sha:refs/tags/$version" ||
    die "the push failed. Check whether the tag got there: git ls-remote --tags origin $version"

  if ! $wait; then
    echo "Pushed $version. The release workflow builds and publishes it; check on it with
  gh run list -R $GH_REPO --workflow release.yml --branch $version"
    return
  fi

  echo "Waiting for the release workflow to start..."
  for _ in {1..24}; do
    run=$(release_run "$version" "$sha") || run=''
    [[ -z $run ]] || break
    sleep 5
  done
  if [[ -z $run ]]; then
    die "$version is pushed, but no release run started in 2 minutes. Look again with
  gh run list -R $GH_REPO --workflow release.yml
If there's still none, GitHub may have dropped the push. Push the tag again, at the same commit:
  git push origin :refs/tags/$version
  git push --no-follow-tags origin $sha:refs/tags/$version"
  fi

  gh run watch "$run" --exit-status --interval 10 ||
    die "the release run failed, or watching it did: gh run view -R $GH_REPO $run --log-failed"
  echo
  gh release view "$version" --json url,assets --jq '.url, (.assets[].name | "  " + .)'
}

main "$@"
