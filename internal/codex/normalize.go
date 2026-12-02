package codex

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func normalize(raw usageResponse, selectedAccount string, now time.Time) (evidence.Observation, error) {
	accountID := raw.AccountID
	if accountID == "" {
		accountID = raw.AccountIDCamel
	}
	if accountID != "" && accountID != selectedAccount {
		return evidence.Observation{}, &cache.FetchError{Kind: cache.FailureAccountMismatch, Err: errors.New("Codex quota response account does not match the credential")}
	}
	base := raw.RateLimit
	baseSource := "rate_limit"
	if base == nil {
		base = raw.RateLimits
		baseSource = "rateLimits"
	}
	if base == nil {
		base = raw.RateLimitsSnake
		baseSource = "rate_limits"
	}
	if base == nil {
		return evidence.Observation{}, errors.New("Codex quota response schema has no base rate limit")
	}
	unknownApplicability := evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}
	windows, err := appendRateWindows(nil, base, "", evidence.ScopeAccount, now, baseSource, "", unknownApplicability)
	if err != nil {
		return evidence.Observation{}, err
	}
	windows, err = appendRateWindows(windows, raw.CodeReviewRateLimit, "code_review_", evidence.Scope("code_review"), now, "code_review_rate_limit", "code_review", evidence.WindowApplicability{Kind: evidence.ApplicabilityFeature, Subject: "code_review"})
	if err != nil {
		return evidence.Observation{}, err
	}
	for additionalIndex, additional := range raw.AdditionalRateLimits {
		id := additional.MeteredFeature
		if id == "" {
			id = additional.LimitName
		}
		if id == "" || additional.RateLimit == nil {
			return evidence.Observation{}, errors.New("Codex quota response has malformed additional limit")
		}
		providerIdentifiers := make([]evidence.ProviderIdentifier, 0, 2)
		if additional.MeteredFeature != "" {
			providerIdentifiers = append(providerIdentifiers, evidence.ProviderIdentifier{Field: "metered_feature", Value: additional.MeteredFeature})
		}
		if additional.LimitName != "" {
			providerIdentifiers = append(providerIdentifiers, evidence.ProviderIdentifier{Field: "limit_name", Value: additional.LimitName})
		}
		windows, err = appendRateWindows(windows, additional.RateLimit, "model_"+safeID(id)+"_", evidence.ScopeModel, now, fmt.Sprintf("additional_rate_limits[%d].rate_limit", additionalIndex), id, evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, providerIdentifiers...)
		if err != nil {
			return evidence.Observation{}, err
		}
	}
	controls := extractControlFacts(raw)
	if creditWindowEvidencePresent(raw.Credits) {
		value := evidence.Value{State: evidence.ValueUnknown}
		if controls.controls.CreditsUnlimited == evidence.ControlTrue {
			value = evidence.Value{State: evidence.ValueUnlimited}
		} else if controls.balance != nil {
			value, err = numericValue(float64(*controls.balance), false)
			if err != nil {
				return evidence.Observation{}, errors.New("Codex credits value is invalid")
			}
		}
		windows = append(windows, evidence.Window{ID: "credits", Scope: evidence.ScopeAccount, Unit: "credits", Limits: []evidence.Limit{{ID: "credits_remaining", Field: evidence.FieldRemaining, Value: value}}, Metadata: &evidence.WindowMetadata{SourceIdentifiers: []string{"credits"}, Category: evidence.WindowCategoryBalance, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}})
	}
	binding := evidence.IdentityHistorical
	if accountID == selectedAccount {
		binding = evidence.IdentityVerified
	}
	observation := evidence.Observation{SchemaVersion: evidence.SchemaV1, Provider: "codex", Profile: "default", Account: evidence.AccountIdentity{LastObserved: selectedAccount, Binding: binding}, Source: sourceIdentity, ObservedAt: now, Freshness: evidence.FreshFresh, Outcome: evidence.OutcomeComplete, Windows: windows, Controls: controls.controls}
	if controls.creditMalformed || controls.rateMalformed || controls.rateConflict || controls.reachedTypeMalformed {
		observation.Outcome = evidence.OutcomePartial
		observation.Failures = append(observation.Failures, evidence.Failure{Scope: "codex_credit_controls", Message: "credit availability or spending-control evidence is malformed or contradictory"})
	}
	if err := observation.Validate(); err != nil {
		return evidence.Observation{}, fmt.Errorf("Codex normalized evidence is invalid: %w", err)
	}
	return observation, nil
}

func creditWindowEvidencePresent(raw jsontext.Value) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	var object map[string]jsontext.Value
	if err := json.Unmarshal(trimmed, &object); err != nil || object == nil {
		return true
	}
	for _, key := range []string{"balance", "unlimited"} {
		value, ok := object[key]
		if ok && len(bytes.TrimSpace(value)) != 0 && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return true
		}
	}
	return false
}

func appendRateWindows(windows []evidence.Window, limit *rateLimit, prefix string, scope evidence.Scope, now time.Time, source, providerID string, applicability evidence.WindowApplicability, providerIdentifiers ...evidence.ProviderIdentifier) ([]evidence.Window, error) {
	if limit == nil {
		return windows, nil
	}
	primary := limit.PrimaryWindow
	primaryField := "primary_window"
	if primary == nil {
		primary = limit.Primary
		primaryField = "primary"
	}
	secondary := limit.SecondaryWindow
	secondaryField := "secondary_window"
	if secondary == nil {
		secondary = limit.Secondary
		secondaryField = "secondary"
	}
	rawWindows := [2]*usageWindow{primary, secondary}
	fallbacks := [2]string{"five_hour", "weekly"}
	var parsed [2]*evidence.Window
	for index, window := range rawWindows {
		if window == nil {
			continue
		}
		value, err := normalizeWindow(window, prefix, fallbacks[index], scope, now, source+"."+[]string{primaryField, secondaryField}[index], providerID, applicability, providerIdentifiers...)
		if err != nil {
			return nil, err
		}
		parsed[index] = &value
	}
	for index, window := range parsed {
		if window != nil {
			windows = append(windows, *window)
			continue
		}
		id := prefix + fallbacks[index]
		for _, present := range parsed {
			if present != nil && string(present.ID) == id {
				id = prefix + fallbacks[1-index]
			}
		}
		windows = append(windows, evidence.Window{ID: evidence.WindowID(id), Scope: scope, Unit: "percent", Limits: []evidence.Limit{{ID: id + "_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueUnknown}}}, Metadata: rateMetadata(nil, providerID, evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, providerIdentifiers...)})
	}
	return windows, nil
}

func normalizeWindow(raw *usageWindow, prefix, fallback string, scope evidence.Scope, now time.Time, source, providerID string, applicability evidence.WindowApplicability, providerIdentifiers ...evidence.ProviderIdentifier) (evidence.Window, error) {
	used := raw.UsedPercent
	if used == nil {
		used = raw.UsedPercentCamel
	}
	if used == nil || float64(*used) < 0 || float64(*used) > 100 {
		return evidence.Window{}, errors.New("Codex quota percentage is outside 0 through 100")
	}
	durationSeconds := 0.0
	if raw.WindowSeconds != nil {
		durationSeconds = float64(*raw.WindowSeconds)
	} else if raw.DurationMinutes != nil {
		durationSeconds = float64(*raw.DurationMinutes) * 60
	}
	if math.IsNaN(durationSeconds) || math.IsInf(durationSeconds, 0) || durationSeconds < 0 || durationSeconds > 315_360_000 {
		return evidence.Window{}, errors.New("Codex quota window duration is invalid")
	}
	id := fallback
	if durationSeconds == 18000 {
		id = "five_hour"
	} else if durationSeconds == 604800 {
		id = "weekly"
	} else if durationSeconds > 0 {
		id = "window_" + strconv.FormatFloat(durationSeconds, 'f', -1, 64)
	}
	id = prefix + id
	usedValue, _ := numericValue(float64(*used), true)
	remainingValue, _ := numericValue(100-float64(*used), true)
	limits := []evidence.Limit{{ID: id + "_used", Field: evidence.Field("used"), Value: usedValue}, {ID: id + "_remaining", Field: evidence.FieldRemaining, Value: remainingValue}}
	if durationSeconds > 0 {
		duration := time.Duration(durationSeconds * float64(time.Second))
		limits = append(limits, evidence.Limit{ID: id + "_duration", Field: evidence.FieldDuration, Value: evidence.Value{State: evidence.ValueUnknown}, Duration: &duration})
	}
	reset, err := resetTime(raw, now)
	if err != nil {
		return evidence.Window{}, err
	}
	if !reset.IsZero() {
		limits = append(limits, evidence.Limit{ID: id + "_reset", Field: evidence.FieldReset, Value: evidence.Value{State: evidence.ValueUnknown}, ResetAt: &reset})
	}
	return evidence.Window{ID: evidence.WindowID(id), Scope: scope, Unit: "percent", Limits: limits, Metadata: rateMetadata([]string{source}, providerID, applicability, providerIdentifiers...)}, nil
}

func resetTime(raw *usageWindow, now time.Time) (time.Time, error) {
	reset := raw.ResetAt
	if reset == nil {
		reset = raw.ResetAtCamel
	}
	if reset != nil {
		return reset.Time, nil
	}
	if raw.ResetAfterSeconds != nil {
		if float64(*raw.ResetAfterSeconds) < 0 || float64(*raw.ResetAfterSeconds) > 315_360_000 {
			return time.Time{}, errors.New("Codex quota reset delay is invalid")
		}
		return now.Add(time.Duration(float64(*raw.ResetAfterSeconds) * float64(time.Second))), nil
	}
	return time.Time{}, nil
}

func numericValue(value float64, bound bool) (evidence.Value, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || (bound && value > 100) {
		return evidence.Value{}, errors.New("invalid numeric value")
	}
	number := evidence.JSONNumber(strconv.FormatFloat(value, 'f', -1, 64))
	state := evidence.ValueDefined
	if value == 0 {
		state = evidence.ValueZero
	}
	return evidence.Value{State: state, Amount: &number}, nil
}

func safeID(value string) string {
	var result strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			result.WriteRune(r)
		} else {
			result.WriteByte('_')
		}
	}
	return result.String()
}

func rateMetadata(sourceIdentifiers []string, providerID string, applicability evidence.WindowApplicability, providerIdentifiers ...evidence.ProviderIdentifier) *evidence.WindowMetadata {
	return &evidence.WindowMetadata{SourceIdentifiers: sourceIdentifiers, ProviderIdentifier: providerID, ProviderIdentifiers: providerIdentifiers, Category: evidence.WindowCategoryRestriction, Applicability: applicability, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}
}
