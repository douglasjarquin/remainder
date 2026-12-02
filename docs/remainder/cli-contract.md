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

Exit 1 means the observation is unavailable, exit 2 means invocation or selection is invalid, exit 3 means a partial observation was rendered, and exit 130 means interruption.
Selecting an unknown or non-applicable pace exits 2 with an explicit undefined-value error.
These meanings are unchanged for `--format json-v2`.
After valid argument parsing selects `json-v2`, unavailable, partial, cancellation, and post-parse selection failures write the envelope to stdout before returning the same exit.
Help, version, malformed arguments, format validation failures, unwritable output, and scalar `value` keep their existing contracts and do not synthesize an envelope.

A consumer must read stdout even when the exit is 1 or 3:

```sh
set +e
output=$(remainder --all --format json-v2 2>remainder.stderr)
status=$?
set -e
case "$status" in
  0|1|3)
    printf '%s
' "$output" | python3 -c 'import json,sys; r=json.load(sys.stdin); print(r["outcome"], len(r["observations"]), len(r["diagnostics"]))'
    ;;
  2|130)
    cat remainder.stderr >&2
    exit "$status"
    ;;
esac
```

The stderr stream remains supplementary human context.
Machine consumers should use stdout diagnostics rather than scraping stderr.

`docs/remainder/fixtures/json-v2-forward-compat.json` exercises the documented forward-compatibility rule with an unfamiliar diagnostic category and additive optional fields.

The observation records last-observed account identity separately from freshness and credential binding.

## All providers

Use `--all` to read the fixed default Codex, Claude, Grok, and Devin contexts concurrently, followed by Cursor on Linux and macOS.
The platform controls this fixed list; it does not inspect credentials to choose providers.
It cannot be combined with provider, profile, or account flags and does not discover profiles.
Mixed JSON contains separate observations and provider-scoped failures; compact output remains one line.
A provider failure preserves other usable observations with exit 3; no usable observations produces exit 1.
Total failure leaves stdout empty for compact, v1 JSON, and TOON output, while `--format json-v2` writes the documented unavailable envelope before exit 1.
Max-age is judged once, when the cache serves a hit, so a cached observation stays in the report with its original timestamp however long another provider takes.
