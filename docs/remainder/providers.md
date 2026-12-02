# Providers and formats

Provider selection and output formats. Moved out of the README.

An explicit `--provider codex --profile default` selection first checks a short-lived, account/source-bound observation cache, then reads `$CODEX_HOME/auth.json` or `~/.codex/auth.json` and makes a bounded request to the Codex usage endpoint on a miss.
It does not log in, refresh credentials, switch accounts, invoke another CLI, or make a generative request.
Codex credit amounts remain in native `credits` units; Remainder does not convert them to dollars, tokens, messages, or task cost.
Credit availability and spending-control facts are additive JSON v2 metadata, not v1 scalar evidence and not permission to spend.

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

## Source binding and window metadata

`observation_metadata` is an additive JSON v2 array aligned by index with `observations`.
It never changes the embedded v1 observation, scalar selectors, compact output, JSON output, TOON output, or cached observation timestamps.
Each entry repeats `provider`, `profile`, and `observed_at` for correlation and adds `source_binding` plus a `windows` object keyed by the selected existing window IDs.
When a window or scope filter selects a subset, only that subset appears.

`source_binding.status` is `established` or `unknown`.
An established `reference` is an opaque local `sbv1_` value derived through a domain-separated hash from the existing provider/profile, response-boundary, source-kind/name, and credential-revision binding inputs.
The same selected context therefore produces the same reference on a live observation and an eligible cache hit.
A different selected source or a replaced credential revision is a different binding and cannot silently reuse the old reference.
A file-backed credential revision fingerprint is metadata-only: `path, size, mtime, ctime, mode, dev, ino`.
Eligible cache hits inspect those fields and never read credential contents or hash them.
The kernel-maintained `ctime` cannot be restored with the user-controlled `mtime`, so a same-size rewrite followed by `mtime` restoration is a different revision when the filesystem records the change.
The residual boundary is the filesystem's POSIX stat timestamp granularity: two metadata writes inside one granularity tick can remain indistinguishable, and cache hits deliberately do not perform content hashing or credential-content reads to resolve that residue.
The reference is not provider account identity, does not prove remote account ownership, and cannot prove that two credential files belong to one subscription.
It is also distinct from the internal credential fingerprint and raw cache key.
It never contains the credential, credential contents, raw credential path, internal fingerprint, or cache key.
When the existing binding cannot be established, or an explicit `--cache=off` invocation bypasses the binding machinery, the status remains `unknown` rather than inventing a source context.
A refresh carries revision evidence from the same already-open credential file used by the provider read; no additional credential read or provider request is made.
When a different stable credential is opened after the initial binding, such as a directory or path swap before the open including an A→B→A swap, the observation is emitted with `unknown` binding and is not written under the earlier namespace, even when the original path is restored before collection returns.
When in-place modification is detected during the Codex credential read, the read fails before any HTTP request.
An already-open descriptor cannot observe a later atomic directory rename; it still reads original file A, so the completed response accurately identifies the credential revision that authenticated the request, and a subsequent invocation observes the new revision.
Keychain-backed Claude and Cursor namespaces are stable source contexts but cannot distinguish a Keychain-only credential rotation without another credential read, so live and cached observations on those routes always use `unknown` source binding.

Window metadata contains only evidence Remainder can establish.
`source_identifiers` records original response field or wire paths when normalization knows them.
`provider_identifier` preserves the provider identifier chosen for the existing v1 display window ID separately from that sanitized ID.
`provider_identifiers` preserves each named raw provider identifier as a `{field,value}` pair when the source supplies more than one identifier field.
`category` is `restriction` for a time-window rate or quota restriction, `balance` for a credit/spend balance, `allowance` for a bounded allowance family, `usage` for usage-only evidence, or `unknown` when the source did not establish one.
`applicability.kind` is `account`, `product`, `feature`, or `unknown`; `subject` is the raw provider product or feature identifier only when that kind is established.
`applicability.execution` is `unknown` in this slice because no provider evidence establishes which native CLI, model, or HC role consumes the window.
A provider product label is therefore not model applicability.
`pool.status` remains `unknown` unless provider evidence establishes a shared pool or jointly limiting relationship.
This first slice establishes no such relationship; identical units, account scope, or nearby windows are never treated as one spendable pool.

Codex metadata preserves the base rate-limit container path, `code_review_rate_limit`, additional rate-limit paths, and all named raw `metered_feature`/`limit_name` identifiers in `provider_identifiers` with their field names.
Only the literal `code_review_rate_limit` evidence has feature applicability to `code_review`.
Additional raw identifiers remain unknown applicability because the pinned source describes them as model-or-feature extras and does not establish which execution consumes them; `metered_feature` remains the existing display identifier when both fields are present.
A reviewer must not select `code_review_*` as ordinary model quota.

Codex `availability_controls` is present only on Codex JSON v2 observation metadata.
Its proven source facts are `credits_has_credits`, `credits_unlimited`, `spend_control_reached`, `rate_limit_allowed`, `rate_limit_limit_reached`, and, when recognized, `rate_limit_reached_type`.
Each boolean fact is exactly `true`, `false`, or `unknown`; absent, null, malformed, or contradictory evidence is never coerced to true.
`credits_has_credits=false` does not contradict a positive balance or `credits_unlimited=true`: those fields are independent source facts in the pinned model, so Remainder preserves all of them.
Only the canonical `rate_limit` object proves `rate_limit_allowed` and `rate_limit_limit_reached`; compatibility aliases can still provide v1 rate windows but do not acquire canonical control provenance.
A recognized `rate_limit_reached_type` is preserved when `rate_limit_limit_reached` is true or unknown and `rate_limit_allowed` is not true.
A recognized reached type combined with `rate_limit_limit_reached=false` or `rate_limit_allowed=true` is contradictory: the type is omitted, each conflicting boolean fact becomes unknown, and the scoped control diagnostic is partial while independent windows and credit facts remain available.
The group carries explicit unknown applicability, and `source_identifiers` lists only the exact upstream wire paths for facts that are actually proven in that observation; old or missing evidence has no synthesized provenance.
A positive finite balance by itself does not set any control, enable extra usage, or grant spending permission.
`extra_usage_enabled` and `spend_cap_status` are always explicit `unknown` in this slice because the pinned evidence does not establish those product semantics.
Remainder has no `spending_allowed` aggregate and cannot guarantee that a later generative request is free, permitted, or eventually charged.
The strict v1 observation carries only the credit balance/unlimited value in native `credits` units; compact, JSON v1, TOON, and scalar selectors do not expose or infer control facts.
A v1 credits window is emitted only when non-null `balance` or `unlimited` evidence (including malformed evidence requiring an unknown value) is present; an empty object or `has_credits` alone does not select a credits window.
Exact decimal inspection rejects negative nonzero balances and nonzero values too small for finite float64 representation instead of rounding them to zero; genuine zero forms remain zero.
Cache-only restoration rejects a metadata sidecar as a whole when persisted controls contradict each other or the bound snapshot, so window metadata cannot survive a forged control state.
For that cross-check, persisted `credits_unlimited=true` requires an unlimited bound credits window, and persisted `credits_unlimited=false` is incompatible with an unlimited bound credits window.
The synthetic matrix in `fixtures/codex-credit-control-examples.json` covers positive balance with unknown controls, reached control with balance remaining, unlimited, zero, missing credit evidence, unknown applicability, `has_credits=false` compatibility, empty/control-only credit sections, and decimal-boundary rejection.

Grok metadata preserves the consumer RPC wire paths for the shared percentage, product entries, and prepaid balance.
A product entry's raw numeric product kind is its provider identifier; a kind with pinned product evidence can establish product applicability to that kind only, while an unspecified or unfamiliar kind keeps applicability unknown.
It does not establish which native CLI or model consumes that product.
The shared percentage, product percentages, and prepaid balance remain separate windows; two HC role templates consuming the same selected context are consumers of one observation, not two provider allowances.

Devin metadata preserves the observed `userStatus.planStatus` field paths.
Daily and weekly quota windows are account-applicable percentage restrictions.
ACU and prompt/flow/flex credit families retain their units and balances with unknown applicability when the response does not establish which SWE invocation or product consumes them.

New cache records store this additive metadata in a sibling mode-0600 `window-metadata.json` sidecar bound to the snapshot binding, generation, provider, observation time, and exact window membership.
Successful read-time revision verification is stored separately in a sibling mode-0600 `source-binding.json` sidecar bound to the snapshot generation, provider, profile, and observation time.
That private sidecar stores the cache directory's internal `binding` hash only to match the snapshot; public JSON v2 emits only the domain-separated `sbv1_` reference and never exposes the cache key, internal `binding` hash, or credential fingerprint.
A cache hit receives an established reference only when that sidecar strictly decodes and matches the cached generation; missing, corrupt, mismatched, or generation-stale sidecars leave the observation servable but render `unknown` binding.
Legacy pre-upgrade records therefore render `unknown` binding until refreshed.
Including `ctime` in the file-backed fingerprint is an intentional cache-namespace upgrade boundary.
File-backed entries written by pre-`ctime` binaries remain under the old pre-`ctime` namespace key, so upgrading starts cold for those providers: `--cache=only` reports unavailable and exits 1 until a normal refresh succeeds.
That refresh fetches through current policy and writes a new `ctime`-bound snapshot plus `source-binding.json`.
A legacy or pre-verification snapshot already under the current namespace key that lacks a valid `source-binding.json` remains servable under existing cache policy, with `source_binding.status` `unknown`.
The strict `snapshot.json` observation schema remains unchanged.
A sidecar is accepted or rejected as a whole: missing, corrupt, mismatched, incomplete, contradictory, or legacy-absent sidecars restore no metadata and their windows render explicit unknown metadata rather than guessed applicability. Contradiction includes category or applicability claims that do not agree with the provider-specific source path and window rules below.
Account applicability cannot carry a subject, and because the current provider slice supplies no established-pool evidence, any established pool in a sidecar is contradictory and rejects that sidecar.
Live JSON v2 and the sidecar writer share one pre-serialization bounds policy: nonempty metadata strings of at most 512 bytes are retained, longer optional identifier strings are omitted rather than truncated, and a relationship whose required string exceeds the bound falls back to unknown.
Dropping one over-limit optional identifier does not drop unrelated windows or other valid identifiers.

The v2 envelope is versioned independently from the v1 observations it embeds.
Consumers must require `schema_version` `v2`, ignore unknown optional fields, and treat unknown diagnostic categories as unknown/unclassified.
Additive optional fields and categories are forward compatible; removing or changing required fields or existing field meanings requires a new envelope version.
Small examples live in [fixtures](fixtures/); see `json-v2-complete.json`, `json-v2-source-context.json`, `json-v2-legacy-metadata.json`, `json-v2-partial-cache-warning.json`, `json-v2-unavailable-backoff.json`, and `json-v2-forward-compat.json`.

The scalar `value` command has no envelope mode.
Compact, v1 JSON, and TOON output are unchanged.
