# Vision

Remainder exists so that a person can understand available quota without operating each provider separately.
It serves its maintainer's local workflow and turns selected provider evidence into usable reports.
It owns one coherent surface for collecting and presenting quota evidence.

## Read evidence, not accounts

Collection is read-only and uses explicitly selected provider contexts.
The tool does not log in, switch accounts, refresh credentials, or make generative requests.
Access to protected credential stores is deliberate and bounded.
Help, version, and invalid invocations do not consult credentials, caches, or providers.
A provider without a usable source reports unavailability rather than inventing a result.
A provider may use its installed helper when that is its documented read-only quota source.
An explicitly enabled fallback may use another installed source when a selected credential file is absent.

## Preserve what the source proves

Reports distinguish known values from unknown, unavailable, and inapplicable evidence.
Zero, exhausted, and unlimited are distinct outcomes, not synonyms for missing data.
Only source-supported facts become claims about balances, windows, or controls.
Unsupported or contradictory source values remain unknown or partial.
An observation does not itself grant permission to spend or route work.
Optional routing recommendations identify the evidence and uncertainty behind them.
Provider-specific quota windows and units remain distinguishable.
An optional aggregate preserves its constituent windows and identifies differing units and reset times.
Partial failures preserve unrelated usable evidence and disclose the failure.

## Reuse safely and report freshness

Cached evidence retains the account and source context known when it was collected.
Reuse never upgrades an unknown identity into a verified one.
A short-lived cache may use a local source fingerprint when account identity is unavailable.
An unverified fingerprint does not claim to prove account equivalence.
Observations retain their original timestamps when reused.
Eligible stale evidence may be served automatically after a temporary failure with prominent freshness labeling.
Cancellation and revoked credentials do not become stale success.
Cache failures do not turn invented or mismatched evidence into a successful report.

## Make evidence useful to people and programs

Compact output offers a concise human-readable report.
Machine-readable and scalar outputs expose underlying evidence without requiring consumers to read credentials.
Output contracts evolve to expose useful evidence and diagnostics, with compatibility impacts made explicit.
Invalid selection, unavailability, partial results, and interruption remain distinguishable.
Multi-provider collection preserves each provider's evidence and failure instead of flattening them into one balance.
Optional background refresh or a local socket can share evidence between invocations.
These local services preserve bounded access, source context, and explicit freshness.
A new provider honors these boundaries without pretending all sources are identical.

## Verify and distribute the actual tool

Offline checks use isolated fixtures rather than real credentials or provider accounts.
Native-source claims distinguish tested behavior from unverified behavior.
Release artifacts are built and checked for their intended platforms.
Documentation identifies source limitations and describes the contracts consumers rely on.
Performance work measures the actual command and preserves correctness.

## Scope

Remainder is not an account manager or credential broker.
It does not execute spending or provider work merely because quota appears available.
Independent applications remain consumers rather than dependencies of the tool.
A change aligns when it makes selected quota evidence more usable while preserving source truth, bounded access, and explicit failure.
A change should be resisted when it fabricates certainty, hides freshness or failure, or turns collection into account control.
