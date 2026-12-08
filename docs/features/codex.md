# Codex remaining and pace semantics

An explicit `--provider codex --profile default` selection reads `$CODEX_HOME/auth.json` or the default Codex home authentication file, then reports remaining percentages for account windows `five_hour` and `weekly`, plus `code_review_*`, `model_*`, and `credits` windows when the source supplies them. Eligible cache hits reuse the original observation timestamp. `--all` includes Codex first. Pace is a per-window `ahead`, `on_pace`, or `behind` status on percentage windows that have remaining, duration, and a future reset.

## Sub-features

| ID | Description | Driver | Evidence |
| --- | --- | --- | --- |
| codex-collection | Fixture usage JSON yields `provider` `codex`, `profile` `default`, `source.kind` `native_file_http`, `source.name` `codex_auth_json`, `freshness` `fresh`, and `outcome` `complete`. Account-scope `percent` windows `five_hour` and `weekly` keep remaining as `100` minus `used_percent`. Code-review, model, and `credits` windows appear only when those source containers are present. | automated `internal/codex/codex_test.go` and `internal/cli/issue5_test.go` | `go test -race -shuffle=on -count=1 ./internal/codex ./internal/cli` |
| codex-boundaries | A missing authentication file exits 1. A profile other than `default` exits 2. An `--account` that does not match the selected credential exits 2. Unauthorized, forbidden, rate-limited, malformed, and schema-drift responses write no report. | automated `internal/codex/codex_test.go`, `internal/cli/issue5_test.go`, and `internal/cli/failure_test.go` | `go test -race -shuffle=on -count=1 ./internal/codex ./internal/cli` |
| codex-pace | Percentage windows with remaining, duration, and a future reset classify spending as `ahead`, `on_pace`, or `behind`. `remainder value --provider codex --profile default --window weekly --field pace` prints that status and a newline. Credits and unknown remaining have no pace scalar. | automated `internal/evidence/pace_test.go` and `internal/cli/issue11_test.go` | `go test -race -shuffle=on -count=1 ./internal/evidence ./internal/cli` |
| codex-cache | `--cache only` reuses one complete cached observation for remaining and pace without a provider request. A miss exits 1. Compact and scalar stderr is `remainder: cached provider evidence is unavailable`. JSON v2 stderr is `remainder: cached quota evidence is unavailable`. | automated `internal/cli/issue6_test.go` and `internal/cli/issue11_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| codex-native-canary | An authorized usable Codex authentication file must establish the actual source route before native certification. | manual source-specific canary | Verified 2026-09-09 on macOS at commit `1c1c9dd1acb059c307de87d20ed02f0c83d76221`: two live `--provider codex --profile default` observations returned exit 0, empty stderr, fresh complete evidence, `native_file_http`/`codex_auth_json`, and the same verified account binding; weekly and model windows, durations and resets, and zero credits were preserved. Recorded in [provider-sources.md](../provider-sources.md). |

## How to get to it (user POV)

- Run `remainder --provider codex --profile default`.
- Add `--format json` or `--format json-v2` to inspect windows, remaining, and pace.
- Select one remaining percentage with `remainder value --provider codex --profile default --window weekly --field remaining`.
- Select pace with `remainder value --provider codex --profile default --window weekly --field pace`.
- `--all` collects Codex first, then Claude, Grok, Devin, and Cursor on Linux or macOS.

## Driving it with the remainder CLI

Preconditions:

- For a live report, the selected Codex authentication file is present and authorized.
- Help, version, and `go test` need no Codex credentials and no network.

- **Help.** Run `remainder --help`. Exit 0. `--provider` is `exact provider selection`; `--cache` accepts `auto`, `off`, or `only` (default `auto`); `value` is listed.
- **Absent auth.** Run `remainder --provider codex --profile default --cache off` with no selected Codex authentication file. Exit 1. Stderr is `remainder: provider evidence is unavailable: Codex authentication file is missing for profile default`. Compact and JSON stdout are empty.
- **JSON v2 unavailable.** Run `remainder --provider codex --profile default --cache off --format json-v2` with no selected Codex authentication file. Exit 1. Stdout is a v2 envelope with `outcome` `unavailable`, empty `observations`, and a diagnostic `category` `quota_collection_failure`, `origin` `provider`, `scope` `collection`, `provider` `codex`, `profile` `default`, `failure_kind` `permanent`, `message` `quota is unavailable`. Stderr is `remainder: quota is unavailable`.
- **Scalar unavailable.** Run `remainder value --provider codex --profile default --window weekly --field remaining --cache off` with no selected Codex authentication file. Exit 1. Same stderr as the compact absent-auth case. Stdout is empty.
- **Complete JSON.** With a complete observation, run `remainder --provider codex --profile default --format json`. Exit 0. JSON fields match `codex-collection`: `schema_version` `v1`, window IDs `five_hour` and `weekly` at least, `scope` `account`, `unit` `percent`, remaining amounts as decimal strings. Automated proof: `go test -race -shuffle=on -count=1 ./internal/codex ./internal/cli`.
- **Scalar remaining.** With that same complete observation, `remainder value --provider codex --profile default --window five_hour --field remaining` prints the remaining percentage and a newline and exits 0. Other usual window IDs are `weekly` and, when present, `credits`.
- **Scalar pace.** With a complete weekly percentage window that has duration and a future reset, `remainder value --provider codex --profile default --window weekly --field pace` prints `ahead`, `on_pace`, or `behind` and a newline and exits 0. Automated proof: `go test -race -shuffle=on -count=1 ./internal/cli`.
- **Cache-only.** Run `remainder --provider codex --profile default --cache only` with no eligible cached observation. Exit 1. Stderr is `remainder: cached provider evidence is unavailable`. Stdout is empty.
- **Cache-only JSON v2.** Run `remainder --provider codex --profile default --cache only --format json-v2` with no eligible cached observation. Exit 1. Stdout is a v2 envelope with `outcome` `unavailable`, empty `observations`, and a diagnostic `category` `quota_collection_failure`, `origin` `cache`, `scope` `cache`, `provider` `codex`, `profile` `default`, `message` `cached quota evidence is unavailable`. Stderr is `remainder: cached quota evidence is unavailable`.
- **Wrong profile.** Run `remainder --provider codex --profile other --cache off`. Exit 2. Stderr is `remainder: invalid evidence selection: Codex native source requires --provider codex --profile default`. Stdout is empty.
- **Account selector.** With a selected credential whose account is not `anyone`, run `remainder --provider codex --profile default --cache off --account anyone`. Exit 2. Stderr is `remainder: evidence account does not match`. Stdout is empty. Automated proof: `go test -race -shuffle=on -count=1 ./internal/cli`.
- **Keychain flag.** Run `remainder --provider codex --profile default --cache off --allow-keychain-prompt`. Exit 2. Stderr is `remainder: invalid command usage: --allow-keychain-prompt requires --provider cursor, --provider claude, or --all`.
- **Cache-off plus refresh.** Run `remainder --provider codex --profile default --cache off --refresh`. Exit 2. Stderr is `remainder: invalid command usage: cache off cannot use max-age, refresh, or stale-on-error`.
- **`--all` inclusion.** Run `remainder --all --format json-v2`. The diagnostics name `codex` first, then `claude`, `grok`, `devin`, and `cursor` on Linux or macOS.
- **Fixture proof.** Run `go test -race -shuffle=on -count=1 ./internal/codex ./internal/cli ./internal/evidence`. Exit 0.

## Gotchas

- Profile must be `default`.
- `--allow-keychain-prompt` is invalid with this provider.
- `--cache off` cannot be combined with `--max-age`, `--refresh`, or `--stale-on-error`.
- Read window IDs from JSON before selecting a model or code-review value. Do not treat `code_review_*` as ordinary model quota.
- Credits use unit `credits`, not percent, and have no pace. Compact, JSON, TOON, and scalar output do not include JSON v2 Codex `availability_controls`.
- Selecting a missing window, unknown remaining, or pace on a non-percentage window exits 2 with `remainder: evidence value is undefined`.
- `--all` includes Codex. Collect it with `--provider codex --profile default` or `--all`.
