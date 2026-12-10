# Help and version

`remainder --help` writes usage to stdout and exits 0. `remainder --version` writes `remainder <version> (github.com/douglasjarquin/remainder)` to stdout and exits 0. Ordinary developer builds print `v0.1.0` in that identity. Neither command observes a provider, reads credentials, or creates a cache. Stderr is empty. Help does not list a `completion` command. `-h` matches `--help`. `-v` matches `--version`.

## Sub-features

| ID | Description | Driver | Evidence |
| --- | --- | --- | --- |
| help-cli | `remainder --help` writes usage to stdout, including `Usage:`, `remainder [flags]`, the `value` command, `-h, --help`, and `-v, --version`. Exit 0. Stderr is empty. Help does not list `completion`. `-h` and `remainder help` print the same text. | automated `internal/cli/cli_test.go`, `internal/cli/issue3_test.go`, and `cmd/remainder-benchmark/main_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli ./cmd/remainder-benchmark` |
| version-cli | `remainder --version` writes `remainder v0.1.0 (github.com/douglasjarquin/remainder)` for an ordinary developer build and exits 0. Stderr is empty. `-v` prints the same identity. | automated `internal/cli/cli_test.go`, `internal/cli/packaged_json_v2_test.go`, and `cmd/remainder-benchmark/main_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli ./cmd/remainder-benchmark` |
| help-no-observe | Help and version perform no credential, cache, or provider access. An empty home directory still exits 0 and does not create a remainder cache. `--help --provider codex --profile default` and `--version --provider codex` still print help or version. | automated `internal/cli/issue3_test.go` and `internal/cli/packaged_json_v2_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| help-unknown | `--unknown` and `--definitely-invalid` exit 2, write empty stdout, print `remainder: unknown flag: ...` on stderr, and print no usage text. `remainder version` exits 2 with `remainder: unknown command "version" for "remainder"`. `remainder quota` exits 2 with `remainder: unknown command "quota" for "remainder"`. | automated `internal/cli/cli_test.go` and `internal/cli/packaged_json_v2_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |

## How to get to it (user POV)

- Run `remainder --help` or `remainder -h` to see usage, flags, and `value`.
- Run `remainder --version` or `remainder -v` to see the embedded identity.
- Run `remainder value --help` or `remainder help value` for the scalar command.

## Driving it with the remainder CLI

Preconditions:

- Help, version, unknown flags, and unknown commands need no credentials and no network.

- **Help.** Run `remainder --help`. Exit 0. Stdout starts with `Read quota evidence from a supported provider`, includes `Usage:`, `remainder [flags]`, Available Commands `help` and `value`, Flags including `-h, --help` and `-v, --version`, and ends with `Use "remainder [command] --help" for more information about a command.`. Stderr is empty. Help does not contain `completion`.
- **Short help.** Run `remainder -h`. Exit 0. Stdout matches `--help`. Stderr is empty.
- **Help command.** Run `remainder help`. Exit 0. Stdout matches `--help`. Stderr is empty.
- **Value help.** Run `remainder value --help`. Exit 0. Stdout starts with `Print one exact quota value` and lists `--field` as `exact value field`. Global Flags still list `--format`, `--provider`, and `--cache`. Stderr is empty.
- **Help value.** Run `remainder help value`. Exit 0. Stdout matches `remainder value --help`.
- **Version.** Run `remainder --version`. Exit 0. For an ordinary developer build, stdout is `remainder v0.1.0 (github.com/douglasjarquin/remainder)` and a newline. Stderr is empty.
- **Short version.** Run `remainder -v`. Exit 0. Stdout matches `--version`.
- **Version is not a command.** Run `remainder version`. Exit 2. Stdout is empty. Stderr is `remainder: unknown command "version" for "remainder"`.
- **Unknown flag.** Run `remainder --unknown`. Exit 2. Stdout is empty. Stderr is `remainder: unknown flag: --unknown`. No usage text.
- **Unknown command.** Run `remainder quota`. Exit 2. Stdout is empty. Stderr is `remainder: unknown command "quota" for "remainder"`. No usage text.
- **Help does not collect.** Run `remainder --help --provider codex --profile default` with an empty home directory. Exit 0. Stdout is the same help text. Stderr is empty. No remainder cache directory is created.
- **Version does not collect.** Run `remainder --version --provider codex`. Exit 0. Stdout is the version identity. Stderr is empty.
- **Fixture proof.** Run `go test -race -shuffle=on -count=1 ./internal/cli ./cmd/remainder-benchmark`. Exit 0.

## Gotchas

- `remainder version` is an unknown command. Use `--version` or `-v`.
- Help and version ignore `--provider`, `--format`, and other report flags. They still print help or version and do not write a JSON v2 envelope.
- Help, version, unknown flags, and unknown commands perform no credential, cache, or provider access.
- Unknown flags and unknown commands print no usage text.
- Help lists a `help` command and does not list `completion`.
- A packaged archive prints the same `remainder <version> (github.com/douglasjarquin/remainder)` shape with that archive's embedded version, not necessarily `v0.1.0`.
