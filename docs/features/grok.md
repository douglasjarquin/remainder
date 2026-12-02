# Grok file collection

Status: the selected macOS file route passed an authorized native canary at commit `b41972ab97a38f855439b5810a1550481b6410af` on 2026-09-10 UTC.
The six-command run returned fresh complete evidence, 100 percent shared allowance remaining, zero prepaid credits, and behind pace, then reused the same cached observation timestamp.
The selected credential file metadata remained unchanged; no login or credential refresh occurred.
This source fix does not change the immutable v0.1.0 or v0.2.0 release artifacts or certify other accounts and platforms.

## Selection and identity

Use `remainder --provider grok --profile default --format json` to inspect the selected observation.
The source selects `GROK_AUTH_JSON`, then `GROK_AUTH_PATH`, then `GROK_HOME/auth.json`, otherwise `$HOME/.grok/auth.json`.
An explicitly empty override is invalid, and inline `GROK_AUTH` is unsupported.
The source opens only the selected owned, bounded regular file and refuses symlinks.
It never invokes another CLI, login, refresh, Keychain, SQLite, or a browser credential store.

The only quota operation is the consumer `GetGrokCreditsConfig` RPC on `grok.com`.
An xAI API key or successful model-list request is not consumer quota evidence and is not a fallback.
The operation has a 15-second timeout, a 64 KiB response bound, and no redirect following.

The returned account binding is `unknown` with no account identifier.
Local email and team hints do not verify the quota account.
An explicit `--account` therefore fails before quota HTTP.
Cache hits retain unknown identity and the original observation timestamp.

## Windows and units

Read exact window IDs from JSON before selecting a value.
Window `credits` describes the shared percentage allowance, with `used` and `remaining` fields.
For example, `remainder value --provider grok --profile default --window credits --field remaining` selects that percentage when defined.

Product windows use `product:<kind>` for both ID and scope.
Known kinds include `api`, `grok_build`, `grok_plugins`, `chat`, `imagine`, and `voice`; unfamiliar numeric kinds remain distinct.
Window `prepaid` contains a separate `remaining` credit balance.
No shared, product, or prepaid pools are added together, and credits are not converted to tokens.
JSON v2 metadata keeps the same separation: the shared percentage, each product percentage, and the prepaid balance have independent window entries and unknown pool status.
A cache metadata sidecar cannot override that boundary; an established-pool claim, product applicability on the shared or prepaid wire paths, or product applicability for an unspecified or unfamiliar kind is contradictory and rejects the whole sidecar. JSON v2 source references are derived only when the revision captured from the already-open credential file used by collection exactly matches the cache binding.
File-backed revision evidence is the metadata-only tuple `path, size, mtime, ctime, mode, dev, ino`; cache hits do not read or hash credential contents.
Its residual boundary is the filesystem POSIX stat timestamp granularity, so two metadata writes inside one tick can remain indistinguishable.
A product entry preserves the raw numeric product kind as its provider identifier; pinned known kinds carry narrow product applicability, unspecified or unfamiliar kinds keep applicability unknown, and the native CLI or model execution mapping remains explicitly unknown.
Two consumer role templates that select the same Grok context therefore reuse one observation and one set of allowances; Remainder never represents the templates as additional provider allowances.
With a valid shared cycle, an omitted usage scalar is the protocol default of zero used, so remaining allowance is 100 percent.
The same rule applies to a present product entry with a valid cycle.
A present prepaid message with an omitted balance means zero credits; an absent prepaid message does not create a balance.
Missing usage without a valid cycle remains unknown.
Source-supplied weekly or monthly start/reset pairs provide cycle provenance; malformed or unsupported periods fail conservatively.

## Mixed reports

`remainder --all --format json` reads the default Codex, Claude, and Grok contexts concurrently and emits them in that order, followed by Cursor on Linux and macOS.
It does not discover additional profiles.
Do not combine `--all` with `--provider`, `--profile`, or `--account`.
Window and scope filters apply separately to each provider.

The JSON envelope contains `outcome`, `observations`, and provider-scoped `failures`.
Each observation retains the ordinary single-provider schema, identity, units, and timestamps.
Compact mixed output is one line containing quoted provider reports.
One failed provider preserves the other observations and returns exit 3; no usable observations returns exit 1 with empty stdout.
A partially defined provider observation also makes the mixed result partial.

Cache policy is applied independently to each provider.
Max-age is judged once, when the cache serves a hit, so a hit stays in the report with its original timestamp while another provider is still running.
Explicit stale-on-error evidence remains subject to the selected freshness policy.

## Implementation

`internal/grok/` owns bounded native credential reads, the private wire decoder, normalization, and provider-level fixtures.
`internal/cli/report.go` preserves single-provider output and dispatches mixed reports to `internal/cli/mixed.go`.

## Scenarios

| ID | Description | Driver | Evidence |
| --- | --- | --- | --- |
| grok-collection | Shared and product percentages, cycles, omitted scalar defaults, zero, unknown, and prepaid credits retain their native meanings. | automated `internal/grok/adapter_test.go`, `internal/grok/source_test.go`, `internal/grok/zero_defaults_test.go`, and `internal/grok/duration_boundary_test.go` | `go test -race -shuffle=on -count=1 ./internal/grok` |
| grok-boundaries | Credential precedence, expired and ambiguous sessions, API keys, nonregular files, redirects, oversized responses, cancellation, and malformed protobuf are bounded. | automated `internal/grok/adapter_test.go`, `internal/grok/wire_test.go`, and `internal/grok/source_test.go` | `go test -race -shuffle=on -count=1 ./internal/grok` |
| grok-cache-binding | Selected source metadata isolates cache records and classifies authorization and retry failures. | automated `internal/grok/cache_failure_test.go` | `go test -race -shuffle=on -count=1 ./internal/grok` |
| grok-cli | Compact, JSON, scalar, missing-source, explicit account, and eligible cache behavior run through Cobra and native Grok fixtures. | automated `internal/cli/grok_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| grok-mixed | Provider ordering, scoped failures, unchanged observation wire format, cache age, selection conflicts, and cancellation preserve usable evidence. | automated `internal/cli/mixed_test.go`, `internal/cli/mixed_runtime_test.go`, and `internal/cli/mixed.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| grok-native-canary | A usable authorized default consumer file establishes the actual quota route, with compact, JSON, scalar, and cache reuse checks. | manual source-specific canary | Passed for the selected macOS context at the source commit above; credential refresh and alternate routes remain excluded. |

The [source matrix](../provider-sources.md) pins the upstream research and authorization boundary.
The private RPC schema is inferred from that implementation, not a published first-party protocol contract.
Controlled fixtures prove implementation behavior only.
