#!/usr/bin/env bash
# Cuts an agls release: tags the tip of origin/main (or of --branch, for a dev build) and pushes the
# tag once you confirm (or pass --yes), which starts release.yml. It returns then; with --wait it
# watches release.yml build and publish the release. See docs/releasing.md.
#
# It never touches your working tree, branches or local tags, so it runs from any checkout. Needs
# `gh`, logged in.
#
# Usage: bin/release_cli.sh [--branch NAME] [--yes] [--wait] [VERSION]   (asks for the version if you leave it out)
#   VERSION    vX.Y.Z, higher than the last release; or a prerelease of it: vX.Y.Z-alpha.N, -beta.N,
#              -rc.N, or -dev.N (an internal build). No agls installs a prerelease by itself.
#   --branch   for a -dev.N version: the branch to build, merged or not, as it is on origin (default: main).
#   --yes      publish without asking, for running headless. Needs the version.
#   --wait     watch the release until it's published.
#
# In the private repository (it has utils/public/PRIVATE), only prereleases can be tagged: a plain
# version is made in the public repository, from a copy of an rc.
set -euo pipefail

# As release.yml checks them, and agls reads them (versionRe in internal/update/releases.go): a number has at most 9 digits.
NUMBERS='v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})'
RELEASE_PATTERN="^$NUMBERS\$"
VERSION_PATTERN="^$NUMBERS(-(dev|alpha|beta|rc)\.[1-9][0-9]{0,8})?\$"
VERSION_HELP='vX.Y.Z, or vX.Y.Z-rc.N (or alpha, beta, dev): numbers without leading zeros, and N from 1'

die() {
  echo "release: $*" >&2
  exit 1
}

# highest: the highest of the vX.Y.Z lines on stdin, or nothing. Other lines are ignored.
highest() {
  { grep -E "$RELEASE_PATTERN" || true; } | sed 's/^v//' | sort -t. -k1,1n -k2,2n -k3,3n | sed -n '$s/^/v/p'
}

# highest_prerelease <vX.Y.Z> <stages>: the highest prerelease of that version on stdin whose stage is
# in <stages>, such as 'alpha|beta|rc' (which sort in that order), or nothing.
highest_prerelease() {
  { grep -E "^${1//./\\.}-($2)\.[1-9][0-9]*$" || true; } | LC_ALL=C sort -t. -k3,3 -k4,4n | sed -n '$p'
}

# next_minor <vX.Y.Z>
next_minor() {
  local major minor
  IFS=. read -r major minor _ <<<"${1#v}"
  echo "v$major.$((minor + 1)).0"
}

# tag_commit <tag>: the commit of origin's tag, fetched. It isn't read from FETCH_HEAD, which another
# fetch in this checkout can replace.
tag_commit() {
  local object
  object=$(git ls-remote --tags --refs origin "refs/tags/$1" | cut -f1)
  [[ -n $object ]] || die "can't find $1 on origin"
  git fetch --quiet --no-tags origin "refs/tags/$1" || die "can't fetch $1 from origin"
  git rev-parse --verify --quiet "$object^{commit}" || die "can't read the commit of $1"
}

# release_run <tag> <sha>: the ID of the tag's release.yml run, or nothing if it hasn't started.
release_run() {
  gh run list --workflow release.yml --event push --branch "$1" --commit "$2" --limit 1 \
    --json databaseId --jq '.[].databaseId'
}

usage() {
  echo "usage: bin/release_cli.sh [--branch NAME] [--yes] [--wait] [vX.Y.Z | vX.Y.Z-rc.N]" >&2
  exit 2
}

main() {
  local sha tags latest suggested base stage stages last since commits='' commit version='' branch=main
  local reply run='' wait=false yes=false
  while (($#)); do
    case $1 in
      --wait) wait=true ;;
      --yes) yes=true ;;
      --branch | --branch=*)
        if [[ $1 == --branch ]]; then
          shift
          (($#)) || usage
        fi
        branch=${1#--branch=}
        [[ -n $branch && $branch != -* ]] || usage
        ;;
      -* | '') usage ;;
      *)
        [[ -z $version ]] || usage
        version=v${1#v}
        [[ $version =~ $VERSION_PATTERN ]] || die "$version isn't $VERSION_HELP"
        ;;
    esac
    shift
  done
  if $yes && [[ -z $version ]]; then die "--yes needs the version"; fi
  cd "$(dirname "${BASH_SOURCE[0]}")/.."
  command -v gh >/dev/null || die "needs the GitHub CLI, gh"
  # Every gh call below uses the repo the tag is pushed to, not gh's default, which can differ.
  GH_REPO=$(git remote get-url --push origin)
  export GH_REPO

  git fetch --quiet --no-tags origin "+refs/heads/$branch:refs/remotes/origin/$branch" ||
    die "can't fetch $branch from origin. Is it pushed?"
  sha=$(git rev-parse "refs/remotes/origin/$branch")

  # The remote's tags, not the local ones, which can be stale or never pushed.
  tags=$(git ls-remote --tags --refs origin | cut -d/ -f3-)
  latest=$(highest <<<"$tags")
  if [[ -n $latest ]]; then suggested=$(next_minor "$latest"); else suggested=v0.1.0; fi
  [[ ! -e utils/public/PRIVATE ]] || suggested=$suggested-rc.1

  echo "Latest release tag: ${latest:-none}"
  if [[ -z $version ]]; then
    read -r -p "New version [$suggested]: " version || die "no version given"
    version=${version:-$suggested}
    version=v${version#v}
    [[ $version =~ $VERSION_PATTERN ]] || die "$version isn't $VERSION_HELP"
  fi
  base=${version%%-*} # a prerelease of vX.Y.Z comes before vX.Y.Z, so it's too late once that's out
  if [[ $version == "$base" && -e utils/public/PRIVATE ]]; then
    die "this is the private repository: tag $base-rc.1 here, and make $base in the public one"
  fi
  # A dev build may be of unreviewed code, so it's made only where it can be kept internal.
  [[ $version != *-dev.* || -e utils/public/PRIVATE ]] ||
    die "$version is a dev build, which is made only in the private repository (it has utils/public/PRIVATE)"
  [[ $branch == main || $version == *-dev.* ]] ||
    die "$version has to come from main. Only a dev build, such as $base-dev.1, can come from $branch"
  if [[ -n $latest ]] &&
    [[ $base == "$latest" || $(printf '%s\n' "$latest" "$base" | highest) != "$base" ]]; then
    die "$version isn't higher than $latest"
  fi
  [[ -z $(git ls-remote --tags --refs origin "refs/tags/$version") ]] || die "$version already exists"

  # since: the release that this one must have new commits after. A prerelease's is the last one of its
  # stage, so that the same commit can go on from alpha to beta, and from rc to the release.
  since=$latest
  if [[ $version != "$base" ]]; then
    stage=${version#*-}
    stage=${stage%.*}
    stages='alpha|beta|rc'
    [[ $stage != dev ]] || stages=dev # internal builds are numbered by themselves, also beside an alpha
    last=$(highest_prerelease "$base" "$stages" <<<"$tags")
    if [[ -n $last ]]; then
      [[ $(printf '%s\n' "$last" "$version" | highest_prerelease "$base" "$stages") == "$version" ]] ||
        die "$version isn't higher than $last"
      [[ $last != "$base-$stage."* ]] || since=$last
    fi
  fi

  # A dev build without the last release in it would be older than that release, and built by an old release.yml.
  # A shallow checkout's history ends early, which would make that check fail for a branch that has it.
  if [[ $branch != main && -n $latest && $(git rev-parse --is-shallow-repository) == true ]]; then
    git fetch --quiet --no-tags --unshallow origin || die "this checkout is shallow, and fetching its full history failed"
  fi
  if [[ $branch != main && -n $latest ]]; then
    commit=$(tag_commit "$latest")
    git merge-base --is-ancestor "$commit" "$sha" ||
      die "$branch doesn't have $latest in it. Rebase it onto origin/main and push it, then release again"
  fi

  if [[ -n $since ]]; then
    commit=$(tag_commit "$since")
    commits=$(git --no-pager log --oneline "$commit..$sha")
    [[ -n $commits ]] || die "nothing to release: origin/$branch (${sha:0:7}) has no commits since $since"
  fi

  echo
  if [[ -n $since ]]; then
    echo "Commits since $since:"
    echo "$commits"
  else
    echo "First release, from:"
    git --no-pager log --oneline -1 "$sha"
  fi
  echo
  if $yes; then
    echo "Publishing $version from $branch at ${sha:0:7}."
  else
    read -r -p "Publish $version from $branch at ${sha:0:7}? [y/N] " reply || reply=''
    if [[ ! $reply =~ ^[Yy]([Ee][Ss])?$ ]]; then
      echo "Nothing pushed."
      exit 1
    fi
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
