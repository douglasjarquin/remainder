# Quota evidence

Status: implemented for deterministic fixtures, unavailable behavior, controlled native Codex collection, and per-window pace derivation.

## Entry points

- `remainder --help` exposes the root report, cache policy flags, and the `value` command.
- `remainder --format compact` renders one deterministic compact observation.
- `remainder --format json` renders one versioned JSON observation.
- `remainder --format toon` renders one TOON document of the same facts JSON preserves.
- `remainder value --provider PROVIDER --profile PROFILE --window WINDOW --field FIELD` emits one exact scalar remaining, reset, duration, or pace value.
- `internal/cli/run.go` and `internal/cli/cache_adapter.go` own Cobra parsing, cache/provider orchestration, output routing, and exit semantics; `internal/cli/clock.go` supplies the ordinary post-collection UTC clock.
- `internal/evidence/evidence.go`, `internal/evidence/parse.go`, `internal/evidence/render.go`, and `internal/evidence/select.go` own the typed observation, parsing, projections, and exact selection.
- `internal/evidence/pace.go` derives per-window pace from one observation and a caller-supplied evaluation clock.
- `internal/codex/adapter.go`, `internal/codex/auth.go`, `internal/codex/source.go`, and `internal/codex/normalize.go` own the selected native source, bounded I/O, source schema, and normalization.
- `internal/cache/` owns versioned complete observations, source/auth metadata bindings, stable kernel locking, eligibility, atomic replacement, and whole-sidecar rejection of provider/window/source-path metadata contradictions. File-backed JSON v2 source references require read-time revision evidence from the already-open credential file to match the selected cache binding exactly.

## Scenarios

| ID | Description | Driver | Evidence |
| --- | --- | --- | --- |
| quota-help | Help prints the command surface to stdout without observing a provider. | automated `internal/cli/cli_test.go` and `internal/cli/issue3_test.go` | `go test -race -shuffle=on -count=1 ./...` |
| quota-invalid | Invalid freshness and incomplete value selection fail with exit 2, stderr diagnostics, and no usage text. | automated `internal/cli/issue3_test.go` and the `cmd/remainder` binary invoked with `--freshness ignored` | `artifacts/issue-3/cli/final-invalid.stderr` |
| quota-compact | Compact output is deterministic, escaped, age-aware, and limited to the requested weekly model scope. | automated `internal/evidence/evidence_test.go` and `internal/cli/issue3_test.go` | `artifacts/issue-3/green-compact-cli.txt` |
| quota-json | JSON preserves schema, source, account, freshness, outcome, failures, windows, units, values, resets, and durations. | automated `internal/evidence/evidence_test.go` and `internal/cli/issue3_test.go` | `go test -race -shuffle=on -count=1 ./...` |
| quota-toon | TOON preserves the same facts as JSON for healthy, zero, unknown, stale-disallowed, partial `--all`, and invalid `--format` cases. | automated `internal/evidence/evidence_test.go` and `internal/cli/issue46_test.go` | `go test -race -shuffle=on -count=1 ./...` |
| quota-scalar | Exact scalar selection emits defined and zero values plus unlimited state, while missing, unknown, stale, wrong-account, and ambiguous data fail. | automated `internal/evidence/evidence_test.go`, `internal/evidence/issue13_test.go`, and `internal/cli/issue3_test.go` | `artifacts/issue-3/green-focused-tests.txt` and the issue #13 readiness evidence |
| quota-malformed | Malformed timestamps and duplicate IDs are rejected before a value can be emitted. | automated `internal/evidence/evidence_test.go` | `artifacts/issue-3/green-focused-tests.txt` |
| quota-partial | Partial evidence is rendered as data and returns a distinct exit 3 with one stderr diagnostic. | automated `internal/cli/issue3_test.go` | `artifacts/issue-3/green-focused-tests.txt` |
| quota-unavailable | The shipped binary reports honest unavailable behavior with exit 1 and empty stdout. | automated `internal/cli/cli_test.go` and the `cmd/remainder` binary | `artifacts/issue-3/cli/final-unavailable.stderr` |
| quota-fresh-trees | Repeated command execution uses fresh Cobra trees and does not leak adapter or flag state. | automated `internal/cli/issue3_test.go` | `artifacts/issue-3/green-focused-tests.txt` |
| codex-native-healthy | Selected synthetic auth and controlled TLS usage responses render compact, JSON, and exact scalar results through Cobra. | automated `internal/codex/codex_test.go` and `internal/cli/issue5_test.go` | `go test -race -shuffle=on -count=1 ./internal/codex ./internal/cli` |
| codex-native-bounds | Missing, malformed, expired, wrong-profile, wrong-account, delayed, oversized, malformed, redirected, rejected, rate-limited, canceled, and schema-drift inputs fail safely without secret disclosure. | automated `internal/codex/codex_test.go` | `go test -race -shuffle=on -count=1 ./internal/codex` |
| codex-credit-controls | Codex credit balance, availability, spend-control, and canonical rate-limit control facts preserve strict true/false/unknown states, independent `has_credits=false` balance/unlimited evidence stays valid, exact decimal boundaries are enforced, empty/control-only credit sections keep merge-compatible v1 selection, malformed and contradictory evidence stays scoped partial, valid unrelated windows remain available, and cache sidecars round-trip or reject semantically inconsistent control metadata as a whole. | automated `internal/codex/controls_test.go`, `internal/cache/window_metadata_test.go`, and `internal/cli/json_v2_controls_test.go` | `go test -race -shuffle=on -count=1 ./internal/codex ./internal/cache ./internal/cli` |
| codex-native-process | A compiled helper process drives the actual Cobra entrypoint against controlled TLS, emits the exact scalar, and records one request per sample. | automated `internal/cli/issue5_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| quota-pace | Percentage windows classify spending as `ahead`, `on_pace`, or `behind` from the same remaining/reset/duration observation, including inclusive threshold ties and zero remaining. | automated `internal/evidence/pace_test.go` | `go test -race -shuffle=on -count=1 ./internal/evidence` |
| quota-pace-unknown | Stale, missing, expired-reset, future-observation, future-cycle, unlimited, unknown, malformed, and ambiguous inputs preserve an explicit unknown reason without a manufactured scalar. | automated `internal/evidence/pace_test.go` and `internal/cli/issue11_test.go` | `go test -race -shuffle=on -count=1 ./internal/evidence ./internal/cli` |
| quota-pace-process | A compiled helper process drives the actual Cobra entrypoint against a controlled Codex HTTP fixture and emits the exact weekly pace scalar. | automated `internal/cli/issue11_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| cache-policy | Invalid modes, negative ages, and incompatible off/only options fail before source or cache work. | automated `internal/cli/issue6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| cache-hit | An eligible cached-only hit returns the complete observation with its original time and historical identity without OAuth parsing, lock waiting, or provider access. | automated `internal/cache/store_test.go`, `internal/cache/process_lock_test.go`, `internal/cli/issue6_test.go`, and `internal/codex/cache_binding_test.go` | `go test -race -shuffle=on -count=1 ./internal/cache ./internal/codex ./internal/cli` |
| cache-refresh | Misses, expiry, future clocks, forced generations, stale-on-transient-error, revocation, and account mismatch preserve age and identity policy. | automated `internal/cache/store_errors_test.go`, `internal/cache/revocation_test.go`, `internal/cache/store_concurrency_test.go`, and `internal/cli/issue6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cache ./internal/cli` |
| cache-storage | Corrupt, partial, unsupported-schema, unavailable-storage, killed-writer, and concurrent older-write cases never expose partial data or overwrite newer/unknown records. | automated `internal/cache/store_errors_test.go`, `internal/cache/store_concurrency_test.go`, and `internal/cache/process_lock_test.go` | `go test -race -shuffle=on -count=1 ./internal/cache` |
| cache-presentation-age | A second presentation cache reports the original observation age instead of restarting the maximum-age window. | automated `internal/cache/issue6_faults_test.go` | `go test -race -shuffle=on -count=1 ./internal/cache` |
| cache-filesystem-faults | Read-only and full filesystems preserve the previous complete snapshot while returning uncached evidence with a storage warning. | manual `internal/cache/testdata/faultprobe/README.md` | Run the isolated Linux filesystem scenarios and retain their exit status and snapshot hashes. |
| cache-process | A compiled helper process drives two actual Cobra executions against one temp auth/cache root and makes one controlled provider request. | automated `internal/cli/issue6_test.go` | `go test -race -shuffle=on -count=1 ./internal/cli` |
| cache-coalescing | At least 12 release-binary processes share one expired observation refresh across weekly/five-hour and used/remaining projections; overlapping forced requests share one newer generation, a later forced request refreshes again, and empty-cache 429 responses record one bounded backoff. | automated `internal/cache/backoff_test.go`, `internal/cache/store_concurrency_test.go`, `internal/codex/failure_test.go`, and `cmd/remainder-benchmark/coalescing_test.go`; manual explicit release workload through `cmd/remainder-benchmark --coalescing-acceptance` | `.artifacts/evidence/issue7/green/coalescing-acceptance.json` |

## Driving it

Run `mise run build` and then drive the root and `value` commands as one-shot processes.

Injectable adapter fixtures are internal test seams only and are not exposed as a public fake-provider mode.

## Expected states and side effects

Exit 0 means usable evidence, including zero and unlimited values.

Exit 1 means the observation is unavailable.

Exit 2 means invocation or selection is invalid, including stale-disallowed, wrong-account, ambiguous, undefined, malformed, and duplicate evidence.

Exit 3 means partial evidence was rendered.

Exit 130 means interruption.

Help, version, and invalid input perform no adapter work.

Help, version, and validation perform no credential, provider, cache, network, telemetry, or account-binding operation.

An eligible cache hit reads only the selected auth file metadata and the bounded cache record.
It retains the provider observation time and labels identity as historical because metadata does not prove the current login.

A file-backed credential revision fingerprint is metadata-only: `path, size, mtime, ctime, mode, dev, ino`.
Eligible cache hits inspect those fields and never read credential contents or hash them.
The kernel-maintained `ctime` cannot be restored with the user-controlled `mtime`, so a same-size rewrite followed by `mtime` restoration is a different revision when the filesystem records the change.
The residual boundary is the filesystem's POSIX stat timestamp granularity: two metadata writes inside one granularity tick can remain indistinguishable, and cache hits deliberately do not perform content hashing or credential-content reads to resolve that residue.

An uncached Codex/default request reads only the selected auth file and performs one bounded read-only usage operation.

Pace is calculated independently for each applicable percentage window.
The calculation assumes uniform allowance through the cycle and uses the original observation time, remaining percentage, reset, and duration.
It records the current calculation time so a cached observation can be re-evaluated after freshness classification.
Stale evidence, a reset that has passed at evaluation time, and an observation later than the evaluation clock are unknown even when the quota inputs would otherwise calculate a status.
The signed reserve is percentage remaining minus cycle time remaining percentage: below `-1` is `ahead` spending faster, above `1` is `behind` spending slower, and both threshold ties are `on_pace`.
This matches [quota-axi's formula and status meanings at pinned revision `d3190237588cdf51046b27a346ff2e834855bf37`](https://github.com/kunchenguid/quota-axi/blob/d3190237588cdf51046b27a346ff2e834855bf37/src/pace.ts#L38-L69); Remainder intentionally omits burn forecasts and aggregate selection scores because issue #11 requires scalar status without cross-pool prediction.
Account, model, short-window, unknown, zero, and unlimited constraints remain separate.
No minimum is selected across incomparable units or pools, and credits are not added to included allowance.

JSON v2 adds index-aligned source-binding and window metadata outside the strict v1 observation.
The opaque local source reference distinguishes the selected source/credential revision without exposing a token, credential path, internal fingerprint, or cache key, and it is not account or subscription identity.
For a file-backed source, read-time verification compares the revision metadata of the file actually opened and read.
A different stable credential opened after initial binding is returned as a fresh observation with unknown binding and is not persisted under the old namespace.
In-place modification detected during the Codex credential read fails that read before any HTTP request.
An atomic directory rename after the descriptor was opened does not change the original file A read through that descriptor, so the completed response accurately identifies the credential revision that authenticated the request, and a later invocation observes the new revision.
Keychain-backed Claude and Cursor routes report unknown binding because their existing namespace evidence cannot distinguish Keychain-only rotation.
Legacy cache entries written before read-time verification sidecars existed render `unknown` source binding until a successful refresh writes a new verified generation.
Including `ctime` in the file-backed fingerprint is an intentional cache-namespace upgrade boundary: pre-`ctime` entries remain under the old namespace key, so upgrading starts cold for file-backed providers; `--cache=only` reports unavailable and exits 1 until a normal refresh fetches successfully and writes a new `ctime`-bound snapshot plus the source-binding sidecar.
A legacy or pre-verification snapshot already under the current namespace key that lacks a valid the source-binding sidecar remains servable under existing cache policy with `source_binding.status` `unknown`.
Codex `code_review_rate_limit` metadata is feature applicability to code review only; additional raw `metered_feature`/`limit_name` identifiers are preserved as field/value pairs separately from sanitized window IDs with unknown execution applicability.
Metadata strings are bounded at 512 bytes before live and cache serialization; over-limit optional identifiers are omitted, not truncated, without discarding unrelated windows.
Consumers must keep operator-declared template relationships outside Remainder and must not treat provider product labels or identical units as joint spendable pools.
Codex credit controls are source facts, not spending permission: positive balance alone does not enable spending, unsupported extra-usage and spend-cap semantics remain `unknown`, malformed or contradictory control evidence is partial, and cached control facts keep the original observation timestamp under the same `sbv1_` source binding rules.

## Gotchas and manual gaps

The observation records last-observed account identity separately from freshness and binding.

Verified binding describes the provider response at observation time; it does not prove the current login or detect later revocation without another observation.

Cached evidence does not prove current login or an unobserved remote revocation.
An observed 401/403 or account mismatch blocks stale fallback until a successful refresh replaces the record or the source binding changes.

The cache root is `os.UserCacheDir()/remainder/v1/<binding-hash>/`.
Directories use mode `0700`, records, additive metadata sidecars, and the never-unlinked stable lock use `0600`, records are bounded, and replacement uses a synced same-directory temporary file plus atomic rename.
Credential values, raw auth payloads, and absolute auth paths are not serialized.

A consumer presentation cache adds to the age of Remainder's original observation.
Consumers should use a short Remainder reuse window for nearby field reads rather than stacking another five-minute TTL and calling the total age five minutes.

`--refresh` captures the starting successful generation before lock acquisition.
Overlapping callers may reuse one observation whose generation is newer than their captured generation, while a caller started after that write captures the new generation and requires another refresh.

Transient failures record a typed retry deadline in the same account/source record guarded by the existing response lock, including when no valid observation exists yet.
Provider deadlines are capped at one minute and an absent, invalid, or elapsed provider deadline receives a one-second local delay.
The deadline suppresses a refresh stampede without changing the last valid observation time or account and expires without creating a permanent lockout.

Codex provider collection is implemented from the selected native file source.
Two authorized native observations passed on 2026-09-09 with the same verified account binding and unchanged credential file metadata.
This verifies the selected macOS route at the recorded source revision; see the [source evidence](../provider-sources.md).

Other provider routes and packaged-release acceptance remain separate work; see the [provider source matrix](../provider-sources.md).
