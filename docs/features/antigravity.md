# Antigravity CLI collection

An explicit `--provider antigravity --profile default` selection on macOS or Linux reads the installed `agy` CLI quota report and reports remaining percentages for windows `gemini_5h`, `gemini_weekly`, `claude_gpt_5h`, and `claude_gpt_weekly`. Account identity is unknown, the observation is not account-cacheable, and `--all` does not include this provider.

## Sub-features

| ID | Description | Driver | Evidence |
| --- | --- | --- | --- |
| antigravity-collection | Fixture `agy -p /quota --output-format json` output with command name `usage` yields a complete observation: `provider` `antigravity`, `profile` `default`, `account.binding` `unknown`, `source.kind` `vendor_cli`, `source.name` `agy_quota`, `freshness` `fresh`, `outcome` `complete`, and four account-scope `percent` windows `gemini_5h`, `gemini_weekly`, `claude_gpt_5h`, and `claude_gpt_weekly` with remaining amounts `50`, `0` (state `zero`), `25`, and `100`. A future `reset_time` is kept; a Unix-epoch reset is omitted. | automated `internal/antigravity/adapter_test.go` | `go test -race -shuffle=on -count=1 ./internal/antigravity` |
| antigravity-boundaries | A bucket without `remaining_fraction` is not treated as full; when no recognized remaining percentages exist, collection fails. An explicit `--account` selector fails as a wrong-account error. | automated `internal/antigravity/adapter_test.go` | `go test -race -shuffle=on -count=1 ./internal/antigravity` |
| antigravity-cache | Cache binding fails because the quota report does not identify an account, so the observation cannot be reused or persisted. | automated `internal/antigravity/adapter_test.go` | `go test -race -shuffle=on -count=1 ./internal/antigravity` |
| antigravity-native-canary | An installed, authenticated `agy` on `PATH` must produce a live Remainder observation before native certification. | manual source-specific canary | Not recorded in this repository. |

## How to get to it (user POV)

- On macOS or Linux, with `agy` on `PATH`, run `remainder --provider antigravity --profile default --cache off`.
- Add `--format json` or `--format json-v2` to inspect windows and identity.
- Select one remaining percentage with `remainder value --provider antigravity --profile default --window gemini_weekly --field remaining --cache off`.
- `--all` does not collect this provider.

## Driving it with the remainder CLI

Preconditions:

- macOS or Linux.
- For a live report, `agy` is on `PATH` and answers `agy -p /quota --output-format json`.
- Help, version, and `go test` need no `agy` and no credentials.

- **Help.** Run `remainder --help`. Exit 0. `--provider` is `exact provider selection`; `--cache` accepts `auto`, `off`, or `only` (default `auto`); `value` is listed.
- **Absent CLI.** Run `remainder --provider antigravity --profile default --cache off` with `agy` missing from `PATH`. Exit 1. Stderr is `remainder: provider evidence is unavailable: Antigravity CLI is unavailable on PATH`. Compact and JSON stdout are empty.
- **JSON v2 unavailable.** Run `remainder --provider antigravity --profile default --cache off --format json-v2` with `agy` missing. Exit 1. Stdout is a v2 envelope with `outcome` `unavailable`, empty `observations`, and a diagnostic `category` `quota_collection_failure`, `origin` `provider`, `scope` `collection`, `provider` `antigravity`, `profile` `default`, `failure_kind` `permanent`, `message` `quota is unavailable`. Stderr is `remainder: quota is unavailable`.
- **Scalar unavailable.** Run `remainder value --provider antigravity --profile default --window gemini_weekly --field remaining --cache off` with `agy` missing. Exit 1. Same stderr as the compact absent-CLI case. Stdout is empty.
- **Complete JSON.** With a complete `agy` quota JSON, run `remainder --provider antigravity --profile default --cache off --format json`. Exit 0. JSON fields match `antigravity-collection`: `schema_version` `v1`, the four window IDs above, `scope` `account`, `unit` `percent`, remaining amounts as decimal strings, duration strings `5h0m0s` and `168h0m0s`, and `account.last_observed` empty. Automated proof: `go test -race -shuffle=on -count=1 ./internal/antigravity`.
- **Scalar remaining.** With that same complete observation, `remainder value --provider antigravity --profile default --window gemini_weekly --field remaining --cache off` prints `0` and a newline and exits 0. Other window IDs are `gemini_5h`, `claude_gpt_5h`, and `claude_gpt_weekly`.
- **Cache-only.** Run `remainder --provider antigravity --profile default --cache only`. Exit 1. Stderr is `remainder: cached provider evidence is unavailable`. Stdout is empty.
- **Account selector.** Run `remainder --provider antigravity --profile default --cache off --account anyone`. Exit 2. Stderr is `remainder: evidence account does not match`. Stdout is empty.
- **Wrong profile.** Run `remainder --provider antigravity --profile other --cache off`. Exit 2. Stderr is `remainder: invalid evidence selection`. Stdout is empty.
- **Keychain flag.** Run `remainder --provider antigravity --profile default --cache off --allow-keychain-prompt`. Exit 2. Stderr is `remainder: invalid command usage: --allow-keychain-prompt requires --provider cursor, --provider claude, or --all`.
- **Cache-off plus refresh.** Run `remainder --provider antigravity --profile default --cache off --refresh`. Exit 2. Stderr is `remainder: invalid command usage: cache off cannot use max-age, refresh, or stale-on-error`.
- **`--all` exclusion.** Run `remainder --all --format json-v2`. The diagnostics name `codex`, `claude`, `grok`, `devin`, and `cursor` on Linux or macOS. They do not name `antigravity`.
- **Fixture proof.** Run `go test -race -shuffle=on -count=1 ./internal/antigravity`. Exit 0.

## Gotchas

- `--all` never includes Antigravity. Collect it only with `--provider antigravity --profile default`.
- `--allow-keychain-prompt` is invalid with this provider.
- `--cache off` cannot be combined with `--max-age`, `--refresh`, or `--stale-on-error`.
- Default `--cache auto` still attempts a live collection and does not persist it; `--cache only` is unavailable.
- Profile must be `default`.
- A Unix-epoch `reset_time` does not appear as a reset limit. Select `--field reset` only when JSON shows `reset_at` on that window.
- A missing `remaining_fraction` is not 100 percent. If none of the four bucket IDs carry a remaining fraction, collection fails rather than emitting empty windows.
- Remaining fractions outside 0 through 1, duplicate bucket IDs, invalid JSON, or a command name other than `usage` or `quota` fail collection.
- When some but not all four windows are present, `outcome` is `partial` and the process exits 3 after writing the report.
- JSON v2 `source_binding.status` stays `unknown`. Window metadata `category`, `applicability.kind`, and `pool.status` stay `unknown`.
