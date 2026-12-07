# Compact, JSON, JSON v2, TOON, and scalar output

The root report defaults to one-line compact output. `--format json` prints the v1 observation, `--format json-v2` prints a v2 envelope around those observations, `--format toon` prints the same facts as a TOON document, and `remainder value` prints one scalar. Help, version, and invalid `--format` do not observe a provider.

## Sub-features

| ID | Description | Driver | Evidence |
| --- | --- | --- | --- |
| output-help | `remainder --help` lists `--format` as `compact, json, json-v2, or toon` (default `compact`) and lists the `value` command. Exit 0. Stderr is empty. | automated `internal/cli/cli_test.go` and `internal/cli/issue46_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| output-compact | Default and `--format compact` write one line that starts with `schema=v1` and includes `provider`, `profile`, `observed_at`, `age_seconds`, `freshness`, `outcome`, `identity`, `account`, `source`, and `windows`. `--window` keeps only that window. `age_seconds` is elapsed from `observed_at`, not restarted at 0. | automated `internal/cli/issue3_test.go` and `internal/cli/issue12_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| output-json | `--format json` writes a v1 observation with `schema_version` `v1` and a trailing newline. Partial evidence still writes the JSON, exits 3, and prints `remainder: partial evidence` on stderr. | automated `internal/cli/issue3_test.go` and `internal/evidence/evidence_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli ./internal/evidence` |
| output-json-v2 | `--format json-v2` writes `schema_version` `v2` with `outcome`, `observations` (embedded v1 observations), and `diagnostics`. A complete report has empty `diagnostics`. Additive `observation_metadata` does not change the embedded v1 observation. | automated `internal/cli/json_v2_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| output-toon | `--format toon` writes a TOON document of the same facts JSON preserves, with a trailing newline. Partial `--all` still writes the document, exits 3, and prints `remainder: partial evidence` on stderr. | automated `internal/cli/issue46_test.go` and `internal/evidence/evidence_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli ./internal/evidence` |
| output-scalar | `remainder value --provider PROVIDER --profile PROFILE --window WINDOW --field FIELD` prints one scalar and a newline. Fields are `remaining`, `reset`, `duration`, and `pace`. `value` does not support `--format json`, `json-v2`, or `toon`, and cannot use `--all`. | automated `internal/cli/issue3_test.go`, `internal/cli/issue46_test.go`, and `internal/evidence/evidence_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli ./internal/evidence` |
| output-invalid | `--format yaml` exits 2, writes empty stdout, does not observe a provider, and prints `remainder: invalid command usage: unsupported format "yaml"` without usage text. | automated `internal/cli/issue46_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| output-unavailable | With no `--provider`, compact, JSON, and TOON exit 1 with empty stdout and stderr `remainder: quota is unavailable; select a supported provider`. JSON v2 uses the same exit and stderr, but stdout is a v2 envelope with `outcome` `unavailable`, empty `observations`, and a diagnostic `category` `invalid_selection`, `origin` `cli`, `scope` `selection`. | automated `internal/cli/cli_test.go` and `internal/cli/json_v2_round6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |

## How to get to it (user POV)

- Run `remainder --help` to see `--format` and `value`.
- Run `remainder --provider PROVIDER --profile PROFILE` for the default compact line.
- Add `--format json`, `--format json-v2`, or `--format toon`.
- Run `remainder value --provider PROVIDER --profile PROFILE --window WINDOW --field remaining` for one scalar. Other fields are `reset`, `duration`, and `pace`.

## Driving it with the remainder CLI

Preconditions:

- Help, version, invalid `--format`, missing `--provider`, and `value` usage errors need no credentials.
- A complete report needs a selected provider and profile. Automated proof uses fixtures through `go test`.

- **Help.** Run `remainder --help`. Exit 0. `--format` is `output format: compact, json, json-v2, or toon` (default `compact`). `value` is listed. Stderr is empty.
- **Value help.** Run `remainder value --help`. Exit 0. `--field` is `exact value field`. Global flags still list `--format`.
- **Invalid format.** Run `remainder --format yaml`. Exit 2. Stdout is empty. Stderr is `remainder: invalid command usage: unsupported format "yaml"`. No usage text.
- **Missing provider, compact/JSON/TOON.** Run `remainder`, `remainder --format json`, or `remainder --format toon`. Exit 1. Stdout is empty. Stderr is `remainder: quota is unavailable; select a supported provider`.
- **Missing provider, JSON v2.** Run `remainder --format json-v2`. Exit 1. Stdout is a v2 envelope with `outcome` `unavailable`, empty `observations`, and a diagnostic `category` `invalid_selection`, `origin` `cli`, `scope` `selection`, `message` `quota is unavailable; select a supported provider`. Stderr is `remainder: quota is unavailable; select a supported provider`.
- **Value flags.** Run `remainder value`. Exit 2. Stderr is `remainder: invalid command usage: value requires --field`. Run `remainder value --field remaining`. Exit 2. Stderr is `remainder: invalid command usage: value requires --provider, --profile, and --window`. Run `remainder value --all --provider codex --profile default --window weekly --field remaining`. Exit 2. Stderr is `remainder: invalid command usage: value cannot use --all`.
- **Value rejects formats.** Run `remainder value --format toon --provider codex --profile default --window weekly --field remaining`. Exit 2. Stdout is empty. Stderr is `remainder: invalid command usage: value does not support format "toon"`. The same exit and empty stdout apply for `--format json` and `--format json-v2`.
- **Complete JSON.** With a complete observation, run `remainder --provider codex --profile default --format json`. Exit 0. Stdout is a v1 observation with `schema_version` `v1`. Automated proof: `go test -race -shuffle=on -count=1 ./internal/cli ./internal/evidence`.
- **Complete JSON v2.** With that same complete observation, `remainder --provider codex --profile default --format json-v2` writes `schema_version` `v2`, `outcome` `complete`, one embedded v1 observation, and empty `diagnostics`.
- **Scalar remaining.** With that same complete observation, `remainder value --provider codex --profile default --window weekly --field remaining` prints the remaining amount and a newline and exits 0.
- **Fixture proof.** Run `go test -race -shuffle=on -count=1 ./internal/cli ./internal/evidence`. Exit 0.

## Gotchas

- `value` is a command, not a `--format`. It inherits `--format` in help, but only the default compact path is accepted.
- JSON v2 writes an envelope when collection or selection fails. Compact, JSON, and TOON leave stdout empty on those failures.
- Compact, JSON, TOON, and scalar output do not include JSON v2 `observation_metadata`, diagnostics, or Codex availability-control facts.
- `--format yaml` is rejected before any provider work. `value --format yaml` is the same unsupported-format error, not the value-specific format error.
- Partial evidence still writes the report and exits 3 with stderr `remainder: partial evidence`.
- `--freshness fresh` rejects stale evidence for every format, including TOON and JSON v2.
