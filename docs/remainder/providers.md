# Providers and formats

Provider selection and output formats. Moved out of the README.

An explicit `--provider codex --profile default` selection first checks a short-lived, account/source-bound observation cache, then reads `$CODEX_HOME/auth.json` or `~/.codex/auth.json` and makes a bounded request to the Codex usage endpoint on a miss.
It does not log in, refresh credentials, switch accounts, invoke another CLI, or make a generative request.

Use `--provider claude --profile default` for the single selected `$CLAUDE_CONFIG_DIR/.credentials.json` or `~/.claude/.credentials.json` context.
On a cache miss, Claude collection verifies the account through the profile endpoint before reading quota.
It preserves session, weekly, model, and separate paid usage windows; see [Claude file collection](docs/features/claude.md) for selectors and source limits.
An absent or expired file returns unavailable; there is no Keychain or refresh fallback.

Use `--provider grok --profile default` for the selected Grok consumer file context.
Shared and product percentages remain separate from prepaid credits, and account identity stays unknown.
See [Grok file collection](docs/features/grok.md) for selectors, source limits, and mixed reports.

Use `--provider cursor --profile default` on Linux for the selected CLI auth file.
Included percentages and spend amounts in cents remain separate, with unknown account identity.
On macOS, a new Cursor observation requires `--allow-keychain-prompt`; editor SQLite remains unsupported; see [Cursor CLI collection](docs/features/cursor.md).

Use `--provider devin --profile default` for the Devin CLI credential file (`DEVIN_CREDENTIALS`, then `$XDG_DATA_HOME/devin/credentials.toml`, then `~/.local/share/devin/credentials.toml`).
On a cache miss, Devin collection makes one bounded Connect JSON `GetUserStatus` call against the credential's API server and normalizes daily and weekly quota percentages, resets, and reported ACU or credit balances.
Account identity is verified through `userStatus.userId`; see [Devin file collection](docs/features/devin.md) for selectors and source limits.

Use `--provider antigravity --profile default --cache off` on macOS or Linux to read the active Antigravity CLI quota.
Remainder runs one bounded `agy -p /quota --output-format json` command and reports the weekly and five-hour windows for Gemini and Claude/GPT.
The command response provides no account identifier, so this explicitly selected provider does not reuse or persist account quota and is excluded from `--all`.

## Formats

The default report is deterministic one-line compact output.

Use `--format json` for the versioned JSON observation, `--format json-v2` for the machine result envelope, `--format toon` for the same facts as a TOON document, or `value --provider PROVIDER --profile PROFILE --window WINDOW --field remaining` for one scalar value.
The scalar fields also include `reset`, `duration`, and `pace`.

## JSON v2 result envelope

`--format json-v2` is opt in and uses the same envelope for one provider and `--all`:

```json
{"schema_version":"v2","outcome":"complete","observations":[],"diagnostics":[]}
```

`outcome` is the overall `complete`, `partial`, or `unavailable` result.
`observations` contains only available observations, each serialized with the unchanged v1 observation schema.
Remainder never invents account, source, window, or observation facts for a provider whose collection failed.
`diagnostics` contains structured supplementary collection, selection, cancellation, and cache facts.

A diagnostic has required `category`, `origin`, and `message` strings.
It adds `provider` and `profile` when they are known, `scope` when a narrower scope is known, and retry timestamps when they apply.
The stable categories are `quota_collection_failure`, `invalid_selection`, `cancellation`, `cache_warning`, and `unknown`.
A quota-collection diagnostic can add optional `failure_kind` when the provider or cache supplied a typed failure.
Stable cache-treatment kinds are `revoked`, `transient`, `permanent`, and `account_mismatch`; a typed rate-limit failure uses the more specific `rate_limited` while keeping the existing transient retry policy.
Provider-specific status handling is preserved, so one provider's forbidden response can be revoked while another's remains transient.
When a cached observation carries a supplemental failure, the strict v1 snapshot remains limited to its original schema.
The cache stores only the sanitized failure classification, scope, index, and provider retry hint in a sibling mode-0600 `supplemental-failures.json` sidecar bound to the snapshot binding, generation, provider, observation time, and failure count.
A matching valid sidecar restores typed metadata for JSON v2 diagnostics on a cache hit; missing, corrupt, or mismatched sidecars are ignored without failing the hit.
The v1 observation encoding remains unchanged.
`unknown` is explicit and is not collapsed into another category.
`origin` identifies the broad decision owner (`provider`, `cache`, or `cli`), while `scope` names the narrower operation or evidence scope.
Messages are sanitized human context only; they are not stable machine keys and never intentionally contain tokens, cookies, credential paths, raw provider response bodies, or raw error chains.

`retry_at` is the effective bounded local cache retry deadline.
`provider_retry_at` is the provider's original retry hint when the current typed provider failure carried one.
They are separate because the cache bounds missing, invalid, and excessive hints; a later backoff diagnostic can expose the effective local deadline without retaining the original hint.

The v2 envelope is versioned independently from the v1 observations it embeds.
Consumers must require `schema_version` `v2`, ignore unknown optional fields, and treat unknown diagnostic categories as unknown/unclassified.
Additive optional fields and categories are forward compatible; removing or changing required fields or existing field meanings requires a new envelope version.
Small examples live in [fixtures](fixtures/); see `json-v2-complete.json`, `json-v2-partial-cache-warning.json`, `json-v2-unavailable-backoff.json`, and `json-v2-forward-compat.json`.

The scalar `value` command has no envelope mode.
Compact, v1 JSON, and TOON output are unchanged.
