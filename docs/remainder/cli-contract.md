# CLI contract

Flags, `--all`, and exit codes. Moved out of the README.

`remainder --help` writes usage to stdout and exits successfully.

`remainder --version` writes the release or source identity to stdout and exits successfully.

An invocation without a provider selection or `--all` writes an honest unavailable message to stderr and exits nonzero.

Use `remainder --provider codex --profile default` for the selected native Codex context.
The `default` profile label means the single `CODEX_HOME` context selected by the process environment; Remainder does not scan or discover other profiles.

Unknown flags and positional commands write an actionable error to stderr and exit nonzero.

The process handles SIGINT through a context-owned interrupt path and returns the conventional 130 exit code when cancellation reaches the CLI.

Exit 0 means the selected evidence is usable, including zero, exhausted, and unlimited values.

Exit 1 means the observation is unavailable, exit 2 means invocation or selection is invalid or an otherwise unclassified failure occurred, exit 3 means a partial observation was rendered, and exit 130 means interruption.
Selecting an unknown or non-applicable pace exits 2 with an explicit undefined-value error.
These meanings are unchanged for `--format json-v2`.
Invocation-validation errors fail before the JSON v2 envelope writer runs: unknown flags, positional arguments, invalid flag syntax, values rejected during option parsing, unsupported format or freshness names, invalid cache-policy combinations, scalar `value` misuse, and mutually exclusive flag combinations such as `--all` with `--provider`, `--profile`, or `--account`.
Those invocations exit 2 with empty stdout, a stderr usage diagnostic, and zero provider calls.
After collection begins, semantic selection failures are structured instead: an unsupported provider, an absent window or scope, a wrong `--account`, or `--freshness fresh` against stale evidence writes a `json-v2` envelope containing an `invalid_selection` diagnostic and exits 2 for a single-provider report.
For `--all`, per-provider selection failures use the same diagnostics while the process exit remains the aggregate availability or partial result.
Unavailable, partial, cancellation, and unexpected post-collection failures also write the envelope before returning their exit.
Help, version, malformed arguments, format validation failures, unwritable output, and scalar `value` keep their existing contracts and do not synthesize an envelope.

A consumer must read stdout even when the exit is 1 or 3.
Exit 2 uses the boundary above: parse stdout when it is nonempty and use the stderr usage diagnostic when stdout is empty.

```sh
set +e
output=$(remainder --all --format json-v2 2>remainder.stderr)
status=$?
set -e
case "$status" in
  0|1|2|3)
    if [ -n "$output" ]; then
      printf '%s
' "$output" | python3 -c 'import json,sys; r=json.load(sys.stdin); print(r["outcome"], len(r["observations"]), len(r["diagnostics"]))'
    else
      cat remainder.stderr >&2
      exit "$status"
    fi
    ;;
  130)
    cat remainder.stderr >&2
    exit "$status"
    ;;
esac
```

The stderr stream remains supplementary human context.
Machine consumers should use stdout diagnostics rather than scraping stderr.

`docs/remainder/fixtures/json-v2-forward-compat.json` exercises the documented forward-compatibility rule with an unfamiliar diagnostic category and additive optional fields.

The observation records last-observed account identity separately from freshness and credential binding.

## JSON v2 source context metadata

When observations are present, the envelope adds `observation_metadata`, an array aligned by index with `observations`.
Each entry repeats `provider`, `profile`, and `observed_at`, then adds `source_binding` and `windows`.
The embedded v1 observations remain authoritative for timestamps, units, values, windows, account identity, freshness, and outcome; consumers must not treat metadata as a replacement observation schema.

`source_binding.status` is `established` only when the cache binding is revision-distinct and the credential revision captured from the same already-open file used for a fresh credential read exactly matches the selected cache binding.
Its `reference` is an opaque `sbv1_` value whose only supported comparisons are equality and inequality.
The same selected context produces the same reference on live and cache-hit paths.
A different selected source or credential revision produces a distinct reference, while `unknown` means no reference is available.
A file-backed credential revision fingerprint is metadata-only: `path, size, mtime, ctime, mode, dev, ino`.
Eligible cache hits inspect those fields and never read credential contents or hash them.
The kernel-maintained `ctime` cannot be restored with the user-controlled `mtime`, so a same-size rewrite followed by `mtime` restoration is a different revision when the filesystem records the change.
The residual boundary is the filesystem's POSIX stat timestamp granularity: two metadata writes inside one granularity tick can remain indistinguishable, and cache hits deliberately do not perform content hashing or credential-content reads to resolve that residue.
Including `ctime` is an intentional cache-namespace upgrade boundary.
File-backed entries written by pre-`ctime` binaries remain under the old pre-`ctime` namespace key, so upgrading starts cold for those providers: `--cache=only` reports unavailable and exits 1 until a normal refresh succeeds.
That refresh fetches through current policy and writes a new `ctime`-bound snapshot plus `source-binding.json`.
A legacy or pre-verification snapshot already under the current namespace key that lacks a valid `source-binding.json` remains servable under existing cache policy, with `source_binding.status` `unknown`.
File-backed read-time verification compares the revision metadata of the file actually opened and read.
When a different stable credential is opened after the initial binding, such as a directory or path swap before the open including an A→B→A swap, the fresh observation remains available with `unknown` binding and is not cached under the old binding.
When in-place modification is detected during the Codex credential read, the read fails before any HTTP request.
An already-open descriptor cannot observe a later atomic directory rename; it still reads original file A, so the completed response accurately identifies the credential revision that authenticated the request, and a later invocation observes the new revision.
Cache entries written before the read-time verification sidecar existed render `unknown` binding until refreshed.
Claude and Cursor macOS Keychain bindings do not distinguish Keychain-only credential revisions, so those routes report `unknown` on both live and cached observations.
The reference is not a provider account ID, does not prove remote account ownership, and is not safe to use as a cache key, credential fingerprint, secret, or cross-machine identity.
It intentionally changes when the underlying local binding inputs change; consumers must not parse it or expect stability across Remainder versions beyond the documented `sbv1` semantics.

The `windows` object is keyed by existing selected window IDs.
Every entry explicitly reports `category`, `applicability`, and `pool`, with `unknown` preserved when evidence is missing.
`provider_identifiers` retains raw provider identifier field/value pairs, including Codex `metered_feature` and `limit_name` when both exist.
Metadata strings over 512 bytes are omitted before live or cached serialization rather than truncated; unrelated windows and valid identifiers remain.
`applicability.execution` is currently always `unknown`; operator or template mappings are consumer-owned facts and must remain separate from provider-proven metadata.
`pool.status` `established` is emitted only for evidence-backed shared-pool or jointly limiting relationships; the current provider slice does not establish one.
Detailed provider evidence and conservative cache-sidecar behavior are defined in [Providers and formats](providers.md#source-binding-and-window-metadata).
Codex entries can also carry `availability_controls` with tri-state source facts for credit availability, spend-control reached state, ordinary rate-limit allowed/reached state, and the recognized reached type.
The control group reports unknown applicability and exact per-field source identifiers only for proven facts.
`extra_usage_enabled` and `spend_cap_status` remain explicit `unknown`; there is no `spending_allowed` field and no positive-balance permission inference.
Malformed or contradictory control evidence produces scoped partial diagnostics while unrelated valid windows remain available.
`credits_has_credits=false` remains compatible with a positive balance or unlimited credits because those are independent upstream facts.
Only canonical `rate_limit.allowed` and `rate_limit.limit_reached` prove the ordinary rate-limit control facts; alias rate-limit containers used for v1 compatibility do not acquire those canonical source identifiers.
A recognized reached type remains only when it does not contradict those facts: `limit_reached=false` or `allowed=true` suppresses the type and makes the conflicting fact unknown with a scoped partial diagnostic, while missing or unknown `limit_reached` permits the type when `allowed` is not true.
Credit balances are validated from their exact decimal token before float64 conversion: negative nonzero and unrepresentably small nonzero values are malformed, while genuine zero forms remain usable zero evidence.
A v1 credits window exists only for non-null balance/unlimited evidence, so empty or control-only `credits` objects keep merge-compatible `no matching evidence` scalar behavior while JSON v2 still reports sourced control facts.
Old cache records without persisted control evidence render every control state as unknown; refreshed records persist the facts in the bound metadata sidecar with the original observation timestamp.
A cache sidecar with well-formed but semantically contradictory controls, controls inconsistent with the bound snapshot, or controls for a non-Codex provider is discarded as a whole, including all window metadata.
The unlimited-credit cross-check is bidirectional: true requires an unlimited bound credits window, while false contradicts one.
Versioned examples include `json-v2-source-context.json` for a live/cache metadata round trip, `json-v2-legacy-metadata.json` for an old cache record whose facts remain unknown, and `codex-credit-control-examples.json` for the documented Codex credit/control shapes.

## All providers

Use `--all` to read the fixed default Codex, Claude, Grok, and Devin contexts concurrently, followed by Cursor on Linux and macOS.
The platform controls this fixed list; it does not inspect credentials to choose providers.
It cannot be combined with provider, profile, or account flags and does not discover profiles.
Mixed JSON contains separate observations and provider-scoped failures; compact output remains one line.
A provider failure preserves other usable observations with exit 3; no usable observations produces exit 1.
Total failure leaves stdout empty for compact, v1 JSON, and TOON output, while `--format json-v2` writes the documented unavailable envelope before exit 1.
Max-age is judged once, when the cache serves a hit, so a cached observation stays in the report with its original timestamp however long another provider takes.
