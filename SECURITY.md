# Security

## Reporting a problem

Please report a security problem privately, not in a public issue: use "Report a vulnerability" on
the repository's Security tab. Say what you ran and what it let you do. Only the latest release gets
fixes.

## What agls trusts and what it does

- It reads: `ps`, `lsof`, `git` and the Claude Code and Codex state folders on this machine. It
  doesn't write to them.
- With `-a` or `traces -H`, it runs `ssh` to other machines, and runs `agls` there. It first
  accepts a new host key of an Incus VM on first sight (`StrictHostKeyChecking=accept-new`, in its
  own known-hosts file), so the first connection to a VM isn't protected against someone in the
  middle. Other hosts use your own SSH configuration.
- `agls traces` and `live-traces` print whole conversations, including tool output, which can hold
  secrets. Review the output before you share it.
- `agls update` downloads a release from GitHub and runs the installer built into agls over the
  running binary. The installer checks the archive's SHA-256 against the release's `checksums.txt`.
  That catches a damaged download, but not a release replaced by someone who can write to the
  repository.
- The installer and the updater send a GitHub token (`GH_TOKEN` or `GITHUB_TOKEN`, if you set one)
  only to `https://api.github.com`, even if `GITHUB_API_URL` names another address.

## Checking a release yourself

Each release's files come with a GitHub build attestation, which says that the repository's release
workflow built them from a given commit. With the GitHub CLI:

```sh
gh attestation verify agls_linux_amd64.tar.gz -R 0xandrewshu/agls
```

`install.sh` doesn't run this, so it verifies integrity, not where the build came from.
