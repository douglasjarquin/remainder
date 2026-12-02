package codex

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/douglasjarquin/remainder/internal/evidence"
)

type controlFacts struct {
	controls              *evidence.AvailabilityControls
	balance               *sourceNumber
	rateAllowedInput      evidence.ControlState
	rateLimitReachedInput evidence.ControlState
	creditMalformed       bool
	rateMalformed         bool
	rateConflict          bool
	reachedTypeMalformed  bool
}

func extractControlFacts(raw usageResponse) controlFacts {
	result := controlFacts{controls: evidence.UnknownAvailabilityControls(), rateAllowedInput: evidence.ControlUnknown, rateLimitReachedInput: evidence.ControlUnknown}
	extractCredits(raw.Credits, &result)
	extractSpendControl(raw.SpendControl, &result)
	extractRateControls(raw.RateLimit, &result)
	extractRateReachedType(raw.RateLimitReachedType, &result)
	reconcileRateLimitReachedType(&result)
	return result
}

func extractCredits(raw jsontext.Value, result *controlFacts) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return
	}
	var object map[string]jsontext.Value
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		result.creditMalformed = true
		return
	}
	hasCredits, malformed := strictBool(object, "has_credits")
	result.controls.CreditsHasCredits = hasCredits
	unlimited, unlimitedMalformed := strictBool(object, "unlimited")
	result.controls.CreditsUnlimited = unlimited
	malformed = malformed || unlimitedMalformed
	if rawBalance, ok := object["balance"]; ok && len(rawBalance) != 0 && !bytes.Equal(bytes.TrimSpace(rawBalance), []byte("null")) {
		if balance, valid := parseCreditBalance(rawBalance); valid {
			result.balance = &balance
		} else {
			malformed = true
		}
	}
	if malformed {
		result.creditMalformed = true
	}
}

func parseCreditBalance(raw jsontext.Value) (sourceNumber, bool) {
	trimmed := bytes.TrimSpace(raw)
	token := string(trimmed)
	if len(trimmed) != 0 && trimmed[0] == '"' {
		var quoted string
		if err := json.Unmarshal(trimmed, &quoted); err != nil {
			return 0, false
		}
		token = strings.TrimSpace(quoted)
	}
	negative, nonzero, valid := decimalSignificance(token)
	if !valid || negative && nonzero {
		return 0, false
	}
	value, err := strconv.ParseFloat(token, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	if math.IsNaN(value) || math.IsInf(value, 0) || nonzero && value == 0 {
		return 0, false
	}
	return sourceNumber(value), true
}

func decimalSignificance(token string) (negative, nonzero, valid bool) {
	if token == "" {
		return false, false, false
	}
	index := 0
	if token[index] == '+' || token[index] == '-' {
		negative = token[index] == '-'
		index++
	}
	digits := false
	for index < len(token) && token[index] >= '0' && token[index] <= '9' {
		digits = true
		nonzero = nonzero || token[index] != '0'
		index++
	}
	if index < len(token) && token[index] == '.' {
		index++
		for index < len(token) && token[index] >= '0' && token[index] <= '9' {
			digits = true
			nonzero = nonzero || token[index] != '0'
			index++
		}
	}
	if !digits {
		return false, false, false
	}
	if index < len(token) && (token[index] == 'e' || token[index] == 'E') {
		index++
		if index < len(token) && (token[index] == '+' || token[index] == '-') {
			index++
		}
		exponentDigits := false
		for index < len(token) && token[index] >= '0' && token[index] <= '9' {
			exponentDigits = true
			index++
		}
		if !exponentDigits {
			return false, false, false
		}
	}
	return negative, nonzero, index == len(token)
}

func extractSpendControl(raw jsontext.Value, result *controlFacts) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return
	}
	var object map[string]jsontext.Value
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		result.creditMalformed = true
		return
	}
	state, malformed := strictBool(object, "reached")
	result.controls.SpendControlReached = state
	if malformed {
		result.creditMalformed = true
		result.controls.SpendControlReached = evidence.ControlUnknown
	}
}

func extractRateControls(limit *rateLimit, result *controlFacts) {
	if limit == nil {
		return
	}
	allowed, malformedAllowed := strictRawBool(limit.Allowed)
	reached, malformedReached := strictRawBool(limit.LimitReached)
	result.rateAllowedInput = allowed
	result.rateLimitReachedInput = reached
	result.controls.RateLimitAllowed = allowed
	result.controls.RateLimitLimitReached = reached
	if malformedAllowed || malformedReached {
		result.rateMalformed = true
		if malformedAllowed {
			result.controls.RateLimitAllowed = evidence.ControlUnknown
		}
		if malformedReached {
			result.controls.RateLimitLimitReached = evidence.ControlUnknown
		}
		return
	}
	if allowed == evidence.ControlTrue && reached == evidence.ControlTrue {
		result.rateConflict = true
		result.controls.RateLimitAllowed = evidence.ControlUnknown
		result.controls.RateLimitLimitReached = evidence.ControlUnknown
	}
}

func extractRateReachedType(raw jsontext.Value, result *controlFacts) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return
	}
	var object map[string]jsontext.Value
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		result.reachedTypeMalformed = true
		return
	}
	rawType, ok := object["type"]
	if !ok || len(rawType) == 0 || bytes.Equal(bytes.TrimSpace(rawType), []byte("null")) {
		return
	}
	var value string
	if err := json.Unmarshal(rawType, &value); err != nil {
		result.reachedTypeMalformed = true
		return
	}
	switch value {
	case "rate_limit_reached", "workspace_owner_credits_depleted", "workspace_member_credits_depleted", "workspace_owner_usage_limit_reached", "workspace_member_usage_limit_reached":
		result.controls.RateLimitReachedType = value
		result.controls.RateLimitReachedTypeSet = true
	}
}

func reconcileRateLimitReachedType(result *controlFacts) {
	if !result.controls.RateLimitReachedTypeSet {
		return
	}
	conflict := false
	if result.rateLimitReachedInput == evidence.ControlFalse {
		result.controls.RateLimitLimitReached = evidence.ControlUnknown
		conflict = true
	}
	if result.rateAllowedInput == evidence.ControlTrue {
		result.controls.RateLimitAllowed = evidence.ControlUnknown
		conflict = true
	}
	if conflict {
		result.controls.RateLimitReachedType = ""
		result.controls.RateLimitReachedTypeSet = false
		result.rateConflict = true
	}
}

func strictBool(object map[string]jsontext.Value, name string) (evidence.ControlState, bool) {
	raw, ok := object[name]
	if !ok {
		return evidence.ControlUnknown, false
	}
	return strictRawBool(raw)
}

func strictRawBool(raw jsontext.Value) (evidence.ControlState, bool) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return evidence.ControlUnknown, false
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return evidence.ControlUnknown, true
	}
	if value {
		return evidence.ControlTrue, false
	}
	return evidence.ControlFalse, false
}
