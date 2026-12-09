# Cache and refresh ownership

The default `--cache auto --max-age 5s` policy reuses an eligible complete provider observation. `--cache off` performs a bounded live read. `--cache only` refuses a miss without a provider request. `--refresh` requires an observation newer than this request's starting generation. `--stale-on-error` returns stale evidence after a transient refresh failure. Help, version, and invalid cache combinations do not observe a provider.

## Sub-features

| ID | Description | Driver | Evidence |
| --- | --- | --- | --- |
| cache-cli-help | `remainder --help` lists `--cache` as `auto, off, or only` (default `auto`), `--max-age` as `maximum cache observation age` (default `5s`), `--refresh` as `require an observation newer than this request's starting generation`, and `--stale-on-error` as `return stale evidence after a transient refresh failure`. Exit 0. Stderr is empty. | automated `internal/cli/cli_test.go` and `cmd/remainder-benchmark/main_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli ./cmd/remainder-benchmark` |
| cache-cli-invalid | `--cache invalid`, `--max-age -1s`, `--cache off` with `--max-age`, `--refresh`, or `--stale-on-error`, and `--cache only` with `--refresh` or `--stale-on-error` exit 2, write empty stdout, print no usage text, and do not observe a provider. | automated `internal/cli/issue6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| cache-cli-only-miss | `--cache only` with no eligible cached observation exits 1. Compact, JSON, TOON, and scalar stderr is `remainder: cached provider evidence is unavailable`. JSON v2 stderr is `remainder: cached quota evidence is unavailable`. | automated `internal/cli/issue6_test.go` and `internal/cli/json_v2_cache_upgrade_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| cache-cli-only-hit | An eligible `--cache only` hit returns the complete observation with its original `observed_at` and makes no provider request. A second Cobra run can reuse that observation. | automated `internal/cli/issue6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| cache-cli-refresh | `--refresh` requires an observation newer than this request's starting generation. It is valid with `--cache auto`. Combined with `--cache only` or `--cache off` it is rejected as `cache-cli-invalid`. | automated `internal/cli/json_v2_controls_test.go`, `internal/cli/failure_test.go`, and `internal/cli/issue6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| cache-cli-stale | `--stale-on-error` may return an expired observation after a transient refresh failure. `--freshness fresh` still rejects that stale observation and exits 2. | automated `internal/cli/issue6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| cache-cli-storage | When cache storage cannot be written, live collection still proceeds and stderr is `remainder: warning: cache storage is unavailable; live collection bypasses caching`. | automated `internal/cli/issue6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |

## How to get to it (user POV)

- Run `remainder --help` to see `--cache`, `--max-age`, `--refresh`, and `--stale-on-error`.
- Run `remainder --provider PROVIDER --profile PROFILE` to use the default `--cache auto --max-age 5s` policy.
- Add `--cache off` for a live read, `--cache only` to reuse a cached observation or fail, `--refresh` to require a newer observation, or `--stale-on-error` to allow stale evidence after a transient refresh failure.
- The same flags apply to `remainder value --provider PROVIDER --profile PROFILE --window WINDOW --field remaining`.

## Driving it with the remainder CLI

Preconditions:

- Help, version, invalid cache combinations, and `--cache only` misses need no credentials and no network.
- A cache hit or live refresh needs a selected provider and an eligible observation. Automated proof uses fixtures through `go test`.

- **Help.** Run `remainder --help`. Exit 0. `--cache` is `cache policy: auto, off, or only` (default `auto`). `--max-age` is `maximum cache observation age` (default `5s`). `--refresh` is `require an observation newer than this request's starting generation`. `--stale-on-error` is `return stale evidence after a transient refresh failure`. Stderr is empty.
- **Value help.** Run `remainder value --help`. Exit 0. The same cache flags appear under Global Flags.
- **Invalid mode.** Run `remainder --cache invalid`. Exit 2. Stdout is empty. Stderr is `remainder: invalid command usage: unsupported cache policy "invalid"`. No usage text. The same exit, empty stdout, and no usage text apply with `--format json-v2`.
- **Negative max-age.** Run `remainder --provider codex --profile default --max-age -1s`. Exit 2. Stdout is empty. Stderr is `remainder: invalid command usage: max-age cannot be negative`.
- **Cache-off plus refresh.** Run `remainder --provider codex --profile default --cache off --refresh`. Exit 2. Stdout is empty. Stderr is `remainder: invalid command usage: cache off cannot use max-age, refresh, or stale-on-error`. The same message applies for `--cache off --max-age 5s` and `--cache off --stale-on-error`.
- **Cache-only plus refresh.** Run `remainder --provider codex --profile default --cache only --refresh`. Exit 2. Stdout is empty. Stderr is `remainder: invalid command usage: cache only cannot use refresh or stale-on-error`. The same message applies for `--cache only --stale-on-error`.
- **Cache-only miss, compact.** Run `remainder --provider codex --profile default --cache only` with no eligible cached observation. Exit 1. Stdout is empty. Stderr is `remainder: cached provider evidence is unavailable`. The same exit, empty stdout, and stderr apply for `--format json` and `--format toon`.
- **Cache-only miss, JSON v2.** Run `remainder --provider codex --profile default --cache only --format json-v2` with no eligible cached observation. Exit 1. Stdout is a v2 envelope with `outcome` `unavailable`, empty `observations`, and a diagnostic `category` `quota_collection_failure`, `origin` `cache`, `scope` `cache`, `provider` `codex`, `profile` `default`, `message` `cached quota evidence is unavailable`. Stderr is `remainder: cached quota evidence is unavailable`.
- **Cache-only miss, scalar.** Run `remainder value --provider codex --profile default --window weekly --field remaining --cache only` with no eligible cached observation. Exit 1. Stdout is empty. Stderr is `remainder: cached provider evidence is unavailable`.
- **Cache-only miss, `--all`.** Run `remainder --all --cache only`. Exit 1. Compact stdout is empty. Stderr names each selected provider as `remainder: PROVIDER/default: cached quota evidence is unavailable`. On Linux or macOS those providers are `codex`, `claude`, `grok`, `devin`, and `cursor`.
- **Default auto, missing auth.** Run `remainder --provider codex --profile default` with no Codex authentication file. Exit 1. Stderr is `remainder: provider evidence is unavailable: Codex authentication file is missing for profile default`. Compact stdout is empty. The same live-collection miss applies with `--cache off` or `--refresh`.
- **Cache-only hit.** With a complete cached observation, `remainder --provider codex --profile default --cache only` reuses the original `observed_at` and exits 0 with no provider request. Automated proof: `go test -race -shuffle=on -count=1 ./internal/cli`.
- **Stale plus freshness.** With an expired observation and a transient refresh failure, `--max-age 1s --stale-on-error --freshness fresh` still exits 2. Automated proof: `go test -race -shuffle=on -count=1 ./internal/cli`.
- **Storage warning.** When cache storage cannot be written, live collection still writes the report and prints `remainder: warning: cache storage is unavailable; live collection bypasses caching`. Automated proof: `go test -race -shuffle=on -count=1 ./internal/cli`.
- **Fixture proof.** Run `go test -race -shuffle=on -count=1 ./internal/cli ./cmd/remainder-benchmark`. Exit 0.

## Gotchas

- `--cache off` cannot be combined with `--max-age`, `--refresh`, or `--stale-on-error`.
- `--cache only` cannot be combined with `--refresh` or `--stale-on-error`. `--cache only --max-age 1h` is accepted.
- `--cache only` without `--provider` or `--all` is the missing-provider error `remainder: quota is unavailable; select a supported provider`, not a cache miss.
- Invalid cache combinations fail before the JSON v2 envelope writer: stdout stays empty.
- JSON v2 cache misses write an envelope. Compact, JSON, TOON, and scalar cache misses leave stdout empty.
- Single-provider compact and scalar cache-miss stderr is `cached provider evidence is unavailable`. JSON v2 and `--all` use `cached quota evidence is unavailable`.
- `--freshness fresh` still rejects a `--stale-on-error` fallback.
- Default `--cache auto` on a miss still attempts a live collection. That is not a cache-miss diagnostic.
- Help, version, and invalid cache combinations perform no credential, cache, or provider access.
- Eligible hits keep the original `observed_at`. Compact `age_seconds` is elapsed from that original time.
