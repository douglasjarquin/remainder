# Published archive installation

`scripts/install.sh` installs a published GitHub Releases archive for the detected host. It verifies that archive against the matching `SHA256SUMS` entry, checks `remainder --version` against the selected tag, and writes the binary to ~/.local/bin (or `REMAINDER_INSTALL_DIR`). The documented one-liner is `curl -fsSL https://raw.githubusercontent.com/douglasjarquin/remainder/main/scripts/install.sh | bash`. `homebrew/remainder.rb` is the Homebrew formula for the same archives. The script does not edit shell profiles, credentials, or provider state.

## Sub-features

| ID | Description | Driver | Evidence |
| --- | --- | --- | --- |
| install-script | On `darwin_arm64`, `linux_arm64`, or `linux_amd64`, `scripts/install.sh` downloads the newest release archive for that target, prints `<archive>: OK` after `SHA256SUMS` verification, writes `remainder` into the install directory, and prints `installed remainder <tag> (github.com/douglasjarquin/remainder) to <dir>/remainder` then `next: remainder --help`. Exit 0. | manual published-release install | `REMAINDER_INSTALL_DIR=DIR bash scripts/install.sh` |
| install-pin | `REMAINDER_VERSION=0.2.2` and `REMAINDER_VERSION=v0.6.2` both install that tag. With a pin, stderr is `install: downloading remainder_<tag>_<target>.tar.gz` and does not print `resolving newest`. Exit 0. | manual published-release install | `REMAINDER_VERSION=0.2.2 REMAINDER_INSTALL_DIR=DIR bash scripts/install.sh`; `REMAINDER_VERSION=v0.6.2 REMAINDER_INSTALL_DIR=DIR bash scripts/install.sh` |
| install-dir | `REMAINDER_INSTALL_DIR` writes `remainder` into that directory with mode `0755`. When the directory is not on `PATH`, stdout also includes `install: <dir> is not on PATH; add it or run <dir>/remainder directly`. When it is on `PATH`, that line is omitted. A non-writable directory exits 1 with stderr `install: cannot write <dir>/remainder; set REMAINDER_INSTALL_DIR to a writable directory`. | manual published-release install | `REMAINDER_INSTALL_DIR=DIR bash scripts/install.sh` |
| install-invalid | `REMAINDER_VERSION=not-a-version` and `REMAINDER_VERSION=v1` exit 1 with stderr `install: invalid REMAINDER_VERSION: ...` and empty stdout. `REMAINDER_VERSION=9.9.9` on `linux_amd64` exits 1 with stderr `install: cannot download remainder_v9.9.9_linux_amd64.tar.gz from v9.9.9`. | manual published-release install | `REMAINDER_VERSION=not-a-version bash scripts/install.sh`; `REMAINDER_VERSION=9.9.9 bash scripts/install.sh` |
| install-homebrew | `homebrew/remainder.rb` is the in-repo formula. The documented Homebrew command is `brew install douglasjarquin/tap/remainder`. The formula pins `darwin_arm64` to `v0.3.0`, `linux_arm64` to `v0.2.1`, and `linux_amd64` to `v0.2.2`, and its `test` expects `remainder v<version>` from `--version`. Homebrew requires a tap, so the file is not installable from this checkout until that tap repository exists. | manual `homebrew/remainder.rb` | [docs/remainder/build-and-verify.md](../remainder/build-and-verify.md) |
| install-identity | After a successful install, `<dir>/remainder --version` exits 0 with stdout `remainder <tag> (github.com/douglasjarquin/remainder)` and empty stderr. `<dir>/remainder --help` exits 0, starts with `Read quota evidence from a supported provider`, and has empty stderr. | manual published-release install | `<dir>/remainder --version`; `<dir>/remainder --help` |

## How to get to it (user POV)

- Run `curl -fsSL https://raw.githubusercontent.com/douglasjarquin/remainder/main/scripts/install.sh | bash` to install the newest archive for this host into ~/.local/bin.
- Set `REMAINDER_VERSION` to pin a tag (`0.6.2` or `v0.6.2`) and `REMAINDER_INSTALL_DIR` to change the destination.
- On Homebrew, the documented command is `brew install douglasjarquin/tap/remainder` after the formula is published to a douglasjarquin/homebrew-tap repository.
- Then run `remainder --help` or `remainder --version`.

## Driving it with the remainder CLI

Preconditions:

- `scripts/install.sh` needs network access to GitHub Releases. Invalid `REMAINDER_VERSION` values fail before any download.
- Help and version after install need no credentials.
- Homebrew is not driven from this checkout. `brew` is not required for the curl installer.

- **Newest archive.** Run `REMAINDER_INSTALL_DIR=DIR bash scripts/install.sh` on `linux_amd64`. Exit 0. Stderr is `install: resolving newest linux_amd64 release` then `install: downloading remainder_v0.6.2_linux_amd64.tar.gz`. Stdout includes `remainder_v0.6.2_linux_amd64.tar.gz: OK`, `installed remainder v0.6.2 (github.com/douglasjarquin/remainder) to <dir>/remainder`, and `next: remainder --help`. Observed newest `linux_amd64` tag: `v0.6.2`.
- **Pin without `v`.** Run `REMAINDER_VERSION=0.2.2 REMAINDER_INSTALL_DIR=DIR bash scripts/install.sh`. Exit 0. Stderr is `install: downloading remainder_v0.2.2_linux_amd64.tar.gz`. Stdout includes `remainder_v0.2.2_linux_amd64.tar.gz: OK` and `installed remainder v0.2.2 (github.com/douglasjarquin/remainder) to <dir>/remainder`. `<dir>/remainder --version` is `remainder v0.2.2 (github.com/douglasjarquin/remainder)`.
- **Pin with `v`.** Run `REMAINDER_VERSION=v0.6.2 REMAINDER_INSTALL_DIR=DIR bash scripts/install.sh`. Exit 0. Stderr is `install: downloading remainder_v0.6.2_linux_amd64.tar.gz`. `<dir>/remainder --version` is `remainder v0.6.2 (github.com/douglasjarquin/remainder)`.
- **Destination not on PATH.** When the install directory is not on `PATH`, stdout includes `install: <dir> is not on PATH; add it or run <dir>/remainder directly`.
- **Destination on PATH.** When the install directory is on `PATH`, that PATH warning is omitted. Stdout still ends with `next: remainder --help`.
- **Unwritable destination.** With a non-writable `REMAINDER_INSTALL_DIR`, exit 1. Stderr includes `install: cannot write <dir>/remainder; set REMAINDER_INSTALL_DIR to a writable directory`.
- **Invalid version.** Run `REMAINDER_VERSION=not-a-version bash scripts/install.sh`. Exit 1. Stdout is empty. Stderr is `install: invalid REMAINDER_VERSION: not-a-version`. `REMAINDER_VERSION=v1` prints `install: invalid REMAINDER_VERSION: v1`.
- **Missing tag.** Run `REMAINDER_VERSION=9.9.9 bash scripts/install.sh` on `linux_amd64`. Exit 1. Stderr ends with `install: cannot download remainder_v9.9.9_linux_amd64.tar.gz from v9.9.9`.
- **Installed help.** Run `<dir>/remainder --help`. Exit 0. Stdout starts with `Read quota evidence from a supported provider`. Stderr is empty.
- **Installed version.** Run `<dir>/remainder --version`. Exit 0. Stdout is `remainder <tag> (github.com/douglasjarquin/remainder)` and a newline. Stderr is empty.
- **Documented curl path.** The README one-liner is `curl -fsSL https://raw.githubusercontent.com/douglasjarquin/remainder/main/scripts/install.sh | bash`. It runs the same `scripts/install.sh` as the checkout command above, with the default destination ~/.local/bin.
- **Homebrew formula.** Read `homebrew/remainder.rb`. It is not installable with `brew install` from this checkout. The documented tap command is `brew install douglasjarquin/tap/remainder`.

## Gotchas

- Supported hosts are `darwin_arm64`, `linux_arm64`, and `linux_amd64`. There is no published `darwin_amd64` archive.
- Releases are per platform. The newest tag overall may not ship this host's archive; the script installs the newest release that does.
- `REMAINDER_VERSION` accepts `0.6.2` or `v0.6.2`. Values that are not `major.minor.patch` fail before download.
- `homebrew/remainder.rb` pins older archives than `scripts/install.sh` currently resolves on `linux_amd64` (`v0.2.2` in the formula, `v0.6.2` from the script). Homebrew also requires a douglasjarquin/homebrew-tap repository; this repository is not that tap.
- Default ~/.local/bin may be missing from `PATH`. The script warns and still writes the binary.
- The installer does not add shell completion, edit profiles, or touch provider credentials.
- `v0.2.3` and earlier archives keep the executable at the archive root; `v0.3.0` and later keep it at bin/remainder. The script accepts both layouts.
