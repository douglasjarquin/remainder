package devin

import (
	json "encoding/json/v2"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

type statusResponse struct {
	UserStatus *userStatus `json:"userStatus"`
	PlanInfo   *planInfo   `json:"planInfo"`
}

type userStatus struct {
	UserID     string      `json:"userId"`
	PlanStatus *planStatus `json:"planStatus"`
}

type planStatus struct {
	PlanStart                   *sourceReset  `json:"planStart"`
	PlanEnd                     *sourceReset  `json:"planEnd"`
	PlanInfo                    *planInfo     `json:"planInfo"`
	DailyQuotaRemainingPercent  *sourceNumber `json:"dailyQuotaRemainingPercent"`
	DailyQuotaResetAtUnix       *sourceReset  `json:"dailyQuotaResetAtUnix"`
	WeeklyQuotaRemainingPercent *sourceNumber `json:"weeklyQuotaRemainingPercent"`
	WeeklyQuotaResetAtUnix      *sourceReset  `json:"weeklyQuotaResetAtUnix"`
	AvailablePromptCredits      *sourceNumber `json:"availablePromptCredits"`
	UsedPromptCredits           *sourceNumber `json:"usedPromptCredits"`
	AvailableFlowCredits        *sourceNumber `json:"availableFlowCredits"`
	UsedFlowCredits             *sourceNumber `json:"usedFlowCredits"`
	AvailableFlexCredits        *sourceNumber `json:"availableFlexCredits"`
	UsedFlexCredits             *sourceNumber `json:"usedFlexCredits"`
	AcuConsumed                 *sourceNumber `json:"acuConsumed"`
	AcuLimit                    *sourceNumber `json:"acuLimit"`
}

type planInfo struct {
	MonthlyPromptCredits *sourceNumber `json:"monthlyPromptCredits"`
	MonthlyFlowCredits   *sourceNumber `json:"monthlyFlowCredits"`
}

type connectError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type sourceNumber struct {
	value         float64
	significand   string
	power         int64
	negative      bool
	minusOne      bool
	representable bool
}

type sourceReset struct {
	time.Time
}

const maxRFC3339Unix = 253402300799

func (n *sourceNumber) UnmarshalJSON(data []byte) error {
	raw := string(data)
	if len(data) > 0 && data[0] == '"' {
		var quoted string
		if err := json.Unmarshal(data, &quoted); err != nil {
			return err
		}
		raw = quoted
	}
	parsed, err := parseSourceNumber(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	*n = parsed
	return nil
}

func parseSourceNumber(raw string) (sourceNumber, error) {
	if raw == "" {
		return sourceNumber{}, errors.New("number is empty")
	}
	index := 0
	negativeSign := false
	if raw[index] == '+' || raw[index] == '-' {
		negativeSign = raw[index] == '-'
		index++
	}
	integerStart := index
	for index < len(raw) && raw[index] >= '0' && raw[index] <= '9' {
		index++
	}
	integerDigits := raw[integerStart:index]
	fractionDigits := ""
	if index < len(raw) && raw[index] == '.' {
		index++
		fractionStart := index
		for index < len(raw) && raw[index] >= '0' && raw[index] <= '9' {
			index++
		}
		fractionDigits = raw[fractionStart:index]
	}
	if len(integerDigits)+len(fractionDigits) == 0 {
		return sourceNumber{}, errors.New("number must contain decimal digits")
	}
	exponent := int64(0)
	if index < len(raw) && (raw[index] == 'e' || raw[index] == 'E') {
		index++
		exponentNegative := false
		if index < len(raw) && (raw[index] == '+' || raw[index] == '-') {
			exponentNegative = raw[index] == '-'
			index++
		}
		exponentStart := index
		for index < len(raw) && raw[index] >= '0' && raw[index] <= '9' {
			index++
		}
		if exponentStart == index {
			return sourceNumber{}, errors.New("number exponent must contain digits")
		}
		exponentCap := int64(len(raw) + 1)
		for _, digit := range raw[exponentStart:index] {
			exponent = exponent*10 + int64(digit-'0')
			if exponent > exponentCap {
				exponent = exponentCap
				break
			}
		}
		if exponentNegative {
			exponent = -exponent
		}
	}
	if index != len(raw) {
		return sourceNumber{}, errors.New("number must be decimal")
	}

	digits := strings.TrimLeft(integerDigits+fractionDigits, "0")
	zero := digits == ""
	power := exponent - int64(len(fractionDigits))
	if trimmed := strings.TrimRight(digits, "0"); len(trimmed) != len(digits) {
		power += int64(len(digits) - len(trimmed))
		digits = trimmed
	}
	value, parseErr := strconv.ParseFloat(raw, 64)
	if parseErr != nil && !errors.Is(parseErr, strconv.ErrRange) {
		return sourceNumber{}, parseErr
	}
	representable := parseErr == nil && !math.IsNaN(value) && !math.IsInf(value, 0)
	if representable && !zero && value == 0 {
		representable = false
	}
	return sourceNumber{
		value:         value,
		significand:   digits,
		power:         power,
		negative:      negativeSign && !zero,
		minusOne:      negativeSign && digits == "1" && power == 0,
		representable: representable,
	}, nil
}

func (r *sourceReset) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var raw string
		if err := json.Unmarshal(data, &raw); err != nil {
			return err
		}
		if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			r.Time = parsed.UTC()
			return nil
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return err
		}
		return r.setUnix(value)
	}
	var value float64
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	return r.setUnix(value)
}

func (r *sourceReset) setUnix(value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 || value > maxRFC3339Unix {
		return errors.New("reset time must be a positive RFC3339-representable epoch")
	}
	r.Time = time.Unix(int64(value), 0).UTC()
	return nil
}
