package evidence

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/douglasjarquin/go-toon"
)

func RenderCompact(observation Observation, now time.Time) (string, error) {
	if err := observation.Validate(); err != nil {
		return "", err
	}
	age := max(now.Sub(observation.ObservedAt), 0)
	buf := make([]byte, 0, 512)
	buf = append(buf, "schema="...)
	buf = append(buf, observation.SchemaVersion...)
	buf = append(buf, " provider="...)
	buf = strconv.AppendQuote(buf, string(observation.Provider))
	buf = append(buf, " profile="...)
	buf = strconv.AppendQuote(buf, string(observation.Profile))
	buf = append(buf, " observed_at="...)
	buf = observation.ObservedAt.AppendFormat(buf, time.RFC3339Nano)
	buf = append(buf, " age_seconds="...)
	buf = strconv.AppendInt(buf, int64(age/time.Second), 10)
	buf = append(buf, " freshness="...)
	buf = append(buf, observation.Freshness...)
	buf = append(buf, " outcome="...)
	buf = append(buf, observation.Outcome...)
	buf = append(buf, " identity="...)
	buf = appendSafeToken(buf, string(observation.Account.Binding))
	buf = append(buf, " account="...)
	buf = strconv.AppendQuote(buf, observation.Account.LastObserved)
	buf = append(buf, " source="...)
	buf = strconv.AppendQuote(buf, observation.Source.Kind+"/"+observation.Source.Name)

	windows := observation.Windows
	if len(windows) > 1 && !slices.IsSortedFunc(windows, compareWindows) {
		windows = slices.Clone(windows)
		slices.SortFunc(windows, compareWindows)
	}
	buf = append(buf, " windows="...)
	for wi, window := range windows {
		if wi > 0 {
			buf = append(buf, ';')
		}
		limits := window.Limits
		if len(limits) > 1 && !slices.IsSortedFunc(limits, compareLimits) {
			limits = slices.Clone(limits)
			slices.SortFunc(limits, compareLimits)
		}
		buf = appendSafeToken(buf, string(window.ID))
		buf = append(buf, '/')
		buf = appendSafeToken(buf, string(window.Scope))
		buf = append(buf, ':')
		for li, limit := range limits {
			if li > 0 {
				buf = append(buf, ',')
			}
			buf = appendSafeToken(buf, string(limit.Field))
			buf = append(buf, '=')
			buf = appendValue(buf, limit.Value, window.Unit)
			if limit.Value.State != ValueDefined && limit.Value.State != ValueZero && window.Unit != "" {
				buf = append(buf, " unit="...)
				buf = appendSafeToken(buf, window.Unit)
			}
			if limit.ResetAt != nil {
				buf = append(buf, " reset="...)
				buf = limit.ResetAt.AppendFormat(buf, time.RFC3339Nano)
			}
			if limit.Duration != nil {
				buf = append(buf, " duration="...)
				buf = append(buf, limit.Duration.String()...)
			}
		}
		if window.Pace != nil {
			buf = append(buf, ' ')
			buf = appendPace(buf, *window.Pace, window.Unit)
		}
	}
	if len(observation.Failures) > 0 {
		buf = append(buf, " failures="...)
		for fi, failure := range observation.Failures {
			if fi > 0 {
				buf = append(buf, ',')
			}
			buf = strconv.AppendQuote(buf, failure.Scope+":"+failure.Message)
		}
	}
	return string(buf), nil
}

func compareWindows(a, b Window) int {
	return cmp.Compare(a.ID, b.ID)
}

func compareLimits(a, b Limit) int {
	return cmp.Compare(a.ID, b.ID)
}

func appendPace(buf []byte, pace Pace, unit string) []byte {
	buf = append(buf, "pace="...)
	buf = appendSafeToken(buf, string(pace.Status))
	buf = append(buf, " pace_calculation="...)
	buf = appendSafeToken(buf, pace.Calculation)
	buf = append(buf, " pace_calculated_at="...)
	buf = pace.CalculatedAt.AppendFormat(buf, time.RFC3339Nano)
	buf = append(buf, " pace_observed_at="...)
	buf = pace.Inputs.ObservedAt.AppendFormat(buf, time.RFC3339Nano)
	buf = append(buf, " pace_remaining="...)
	buf = appendValue(buf, pace.Inputs.Remaining, unit)
	if pace.Reason != "" {
		buf = append(buf, " pace_reason="...)
		buf = appendSafeToken(buf, pace.Reason)
	}
	if pace.Inputs.ResetAt != nil {
		buf = append(buf, " pace_reset="...)
		buf = pace.Inputs.ResetAt.AppendFormat(buf, time.RFC3339Nano)
	}
	if pace.Inputs.Duration != nil {
		buf = append(buf, " pace_duration="...)
		buf = append(buf, pace.Inputs.Duration.String()...)
	}
	if pace.TimeRemainingPercent != nil {
		buf = append(buf, " pace_time_remaining="...)
		buf = append(buf, pace.TimeRemainingPercent.String()...)
		buf = append(buf, "percent"...)
	}
	if pace.ReservePercentPoints != nil {
		buf = append(buf, " pace_reserve="...)
		buf = append(buf, pace.ReservePercentPoints.String()...)
		buf = append(buf, "percentage_points"...)
	}
	return buf
}

func appendSafeToken(buf []byte, value string) []byte {
	if value == "" || needsQuoting(value) {
		return strconv.AppendQuote(buf, value)
	}
	return append(buf, value...)
}

func needsQuoting(value string) bool {
	for i := range len(value) {
		b := value[i]
		if b >= 0x80 {
			return strings.IndexFunc(value[i:], func(r rune) bool {
				return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || strings.ContainsRune(" \t\r\n;:=/,\\\"", r)
			}) >= 0
		}
		if b < 0x20 || b == 0x7f || b == ' ' || b == ';' || b == ':' || b == '=' || b == '/' || b == ',' || b == '\\' || b == '"' {
			return true
		}
	}
	return false
}

func appendValue(buf []byte, value Value, unit string) []byte {
	switch value.State {
	case ValueDefined, ValueZero:
		if value.Amount == nil {
			return append(buf, "unknown"...)
		}
		buf = append(buf, value.Amount.String()...)
		return appendSafeToken(buf, unit)
	case ValueUnknown:
		return append(buf, ValueUnknown...)
	case ValueUnlimited:
		return append(buf, ValueUnlimited...)
	case ValueNotApplicable:
		return append(buf, ValueNotApplicable...)
	default:
		return append(buf, "unknown"...)
	}
}

type jsonObservation struct {
	SchemaVersion string          `json:"schema_version"`
	Provider      Provider        `json:"provider"`
	Profile       Profile         `json:"profile"`
	Account       AccountIdentity `json:"account"`
	Source        SourceIdentity  `json:"source"`
	ObservedAt    string          `json:"observed_at"`
	SourceAt      *string         `json:"source_at,omitempty"`
	Freshness     Freshness       `json:"freshness"`
	Outcome       Outcome         `json:"outcome"`
	Windows       []jsonWindow    `json:"windows"`
	Failures      []Failure       `json:"failures,omitempty"`
}

type jsonWindow struct {
	ID     WindowID    `json:"id"`
	Scope  Scope       `json:"scope"`
	Unit   string      `json:"unit"`
	Limits []jsonLimit `json:"limits"`
	Pace   *jsonPace   `json:"pace,omitempty"`
}

type jsonPace struct {
	Status               PaceStatus     `json:"status"`
	Reason               string         `json:"reason,omitempty"`
	Calculation          string         `json:"calculation"`
	CalculatedAt         string         `json:"calculated_at"`
	Inputs               jsonPaceInputs `json:"inputs"`
	TimeRemainingPercent *json.Number   `json:"time_remaining_percent,omitempty"`
	ReservePercentPoints *json.Number   `json:"reserve_percent_points,omitempty"`
}

type jsonPaceInputs struct {
	ObservedAt string  `json:"observed_at"`
	Remaining  Value   `json:"remaining"`
	ResetAt    *string `json:"reset_at,omitempty"`
	Duration   *string `json:"duration,omitempty"`
}

type jsonLimit struct {
	ID       string       `json:"id"`
	Field    Field        `json:"field"`
	State    ValueState   `json:"state"`
	Amount   *json.Number `json:"amount,omitempty"`
	ResetAt  *string      `json:"reset_at,omitempty"`
	Duration *string      `json:"duration,omitempty"`
}

func RenderJSON(observation Observation) ([]byte, error) {
	if err := observation.Validate(); err != nil {
		return nil, err
	}
	result := jsonObservation{
		SchemaVersion: observation.SchemaVersion,
		Provider:      observation.Provider,
		Profile:       observation.Profile,
		Account:       observation.Account,
		Source:        observation.Source,
		ObservedAt:    observation.ObservedAt.Format(time.RFC3339Nano),
		Freshness:     observation.Freshness,
		Outcome:       observation.Outcome,
		Failures:      observation.Failures,
	}
	if observation.SourceAt != nil {
		value := observation.SourceAt.Format(time.RFC3339Nano)
		result.SourceAt = &value
	}
	windows := observation.Windows
	if len(windows) > 1 && !slices.IsSortedFunc(windows, compareWindows) {
		windows = slices.Clone(windows)
		slices.SortFunc(windows, compareWindows)
	}
	for _, window := range windows {
		limits := window.Limits
		if len(limits) > 1 && !slices.IsSortedFunc(limits, compareLimits) {
			limits = slices.Clone(limits)
			slices.SortFunc(limits, compareLimits)
		}
		parsed := jsonWindow{ID: window.ID, Scope: window.Scope, Unit: window.Unit}
		for _, limit := range limits {
			item := jsonLimit{ID: limit.ID, Field: limit.Field, State: limit.Value.State, Amount: limit.Value.Amount}
			if limit.ResetAt != nil {
				value := limit.ResetAt.Format(time.RFC3339Nano)
				item.ResetAt = &value
			}
			if limit.Duration != nil {
				value := limit.Duration.String()
				item.Duration = &value
			}
			parsed.Limits = append(parsed.Limits, item)
		}
		if window.Pace != nil {
			parsed.Pace = renderJSONPace(*window.Pace)
		}
		result.Windows = append(result.Windows, parsed)
	}
	return json.Marshal(result)
}

func RenderTOON(observation Observation) ([]byte, error) {
	encoded, err := RenderJSON(observation)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var facts any
	if err := decoder.Decode(&facts); err != nil {
		return nil, err
	}
	return toon.Marshal(facts)
}

func renderJSONPace(pace Pace) *jsonPace {
	result := &jsonPace{
		Status:               pace.Status,
		Reason:               pace.Reason,
		Calculation:          pace.Calculation,
		CalculatedAt:         pace.CalculatedAt.Format(time.RFC3339Nano),
		Inputs:               jsonPaceInputs{ObservedAt: pace.Inputs.ObservedAt.Format(time.RFC3339Nano), Remaining: pace.Inputs.Remaining},
		TimeRemainingPercent: pace.TimeRemainingPercent,
		ReservePercentPoints: pace.ReservePercentPoints,
	}
	if pace.Inputs.ResetAt != nil {
		value := pace.Inputs.ResetAt.Format(time.RFC3339Nano)
		result.Inputs.ResetAt = &value
	}
	if pace.Inputs.Duration != nil {
		value := pace.Inputs.Duration.String()
		result.Inputs.Duration = &value
	}
	return result
}
