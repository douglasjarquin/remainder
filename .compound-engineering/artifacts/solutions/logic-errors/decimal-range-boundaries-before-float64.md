---
title: Classify decimal range boundaries before float64 conversion
date: 2026-12-02
category: logic-errors
module: internal/devin
problem_type: logic_error
component: data_model
symptoms:
  - Exact percentages slightly above 100 rounded to 100 and produced complete evidence
root_cause: logic_error
resolution_type: code_fix
severity: medium
tags: [decimal-precision, float64, devin, range-validation]
---

# Classify decimal range boundaries before float64 conversion

## Problem
Devin quota percentages are decimal wire values, but the upper-bound check used their `float64` projection.
A source value slightly above 100 could round to exactly 100 and be emitted as a complete, defined 100 percent remaining observation.

## Symptoms
- `100.00000000000000001` was accepted as 100 instead of failing the quota-percentage range check.
- Quoted and exponent spellings of the same value also exited successfully with empty stderr instead of failing with empty stdout.

## What Didn't Work
- Checking `value > 100` after `strconv.ParseFloat` cannot see distinctions that conversion to binary floating point has already erased.
- Exact decimal metadata used for sign and sentinel classification did not help while the range boundary still read only the rounded `float64` field.

## Solution
Retain the normalized decimal significand and base-10 power in `sourceNumber` alongside the compatibility `float64` value.
Classify the upper bound from that exact representation before using the projected value for display or arithmetic:

```go
leadingOffset := int64(len(value.significand) - 1)
if value.power > math.MaxInt64-leadingOffset {
	return true
}
magnitude := value.power + leadingOffset
return magnitude > 2 || magnitude == 2 && (value.significand != "1" || value.power != 2)
```

The comparison uses decimal magnitude rather than expanding the exponent.
This handles very large positive or negative exponents in time and memory proportional to the input text, not the exponent's numeric magnitude.

## Why This Works
A normalized nonzero decimal is its significand integer multiplied by a power of ten.
The position of its leading decimal digit determines whether it can be near 100; exact equality with 100 has one normalized form, significand `1` and power `2`.
That classification is independent of binary floating-point rounding, so values just below or exactly at the boundary remain accepted while values just above it remain rejected.

## Prevention
- When wire decimals define sign, sentinel, representability, or range semantics, classify those semantics from the exact significand and power before using a `float64` projection.
- Regression probes should include exact boundary spellings, immediately-below spellings, immediately-above spellings, quoted numbers, exponent notation, overflow, and underflow.
- `internal/devin/sentinel_test.go` and `internal/cli/devin_test.go` now hold the focused Devin percentage boundary regressions.
- The preferred owner pattern is one exact-decimal classification helper per boundary or semantic decision, not ad hoc comparisons against rounded projections at call sites.

## Related Issues
- `douglasjarquin/remainder#65`
