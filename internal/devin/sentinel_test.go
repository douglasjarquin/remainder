package devin

import (
	json "encoding/json/v2"
	"fmt"
	"testing"

	"github.com/douglasjarquin/remainder/internal/evidence"
)

const sentinelBase = `"userId":"user-test","planStatus":{"planStart":"2026-09-17T13:57:49Z","planEnd":"2026-10-17T13:57:49Z","dailyQuotaRemainingPercent":80,"dailyQuotaResetAtUnix":"1790064000","weeklyQuotaRemainingPercent":60,"weeklyQuotaResetAtUnix":"1790496000",%s}`

func normalizeSentinelPayload(t *testing.T, fields string) evidence.Observation {
	t.Helper()
	var payload statusResponse
	if err := json.Unmarshal([]byte(`{"userStatus":{`+fmt.Sprintf(sentinelBase, fields)+`}}`), &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	observation, err := normalize(&payload, "", testNow)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	return observation
}

func TestNormalize_recognizedUnlimitedSentinelForEachField(t *testing.T) {
	for _, sentinel := range []string{`-1`, `-1.0`, `"-1"`, `"-1.0"`, `-1e0`} {
		t.Run(sentinel, func(t *testing.T) {
			observation := normalizeSentinelPayload(t, fmt.Sprintf(`"acuConsumed":"12.5","acuLimit":%[1]s,"availablePromptCredits":%[1]s,"availableFlowCredits":%[1]s,"availableFlexCredits":%[1]s,"planInfo":{"monthlyPromptCredits":%[1]s,"monthlyFlowCredits":%[1]s}`, sentinel))

			if observation.Outcome != evidence.OutcomeComplete {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			acu := findWindow(t, observation, "acu")
			assertLimit(t, acu, "acu_used", "12.5")
			assertState(t, acu, "acu_remaining", evidence.ValueUnlimited)
			for _, id := range []string{"prompt_credits", "flow_credits", "flex_credits"} {
				window := findWindow(t, observation, id)
				assertState(t, window, id+"_remaining", evidence.ValueUnlimited)
				assertState(t, window, id+"_used", evidence.ValueNotApplicable)
			}
			assertState(t, findWindow(t, observation, "prompt_credits"), "prompt_credits_limit", evidence.ValueUnlimited)
			assertState(t, findWindow(t, observation, "flow_credits"), "flow_credits_limit", evidence.ValueUnlimited)
		})
	}
}

func TestNormalize_unsupportedNegativeAllowancesStayUnknownAndPartial(t *testing.T) {
	for _, negative := range []string{`-2`, `-0.5`, `"-2"`, `-1.5`, `-1000000`} {
		t.Run(negative, func(t *testing.T) {
			observation := normalizeSentinelPayload(t, fmt.Sprintf(`"acuConsumed":"12.5","acuLimit":%[1]s,"availablePromptCredits":%[1]s,"usedPromptCredits":"10","availableFlowCredits":%[1]s,"availableFlexCredits":%[1]s,"planInfo":{"monthlyPromptCredits":%[1]s,"monthlyFlowCredits":%[1]s}`, negative))

			if observation.Outcome != evidence.OutcomePartial {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			acu := findWindow(t, observation, "acu")
			assertLimit(t, acu, "acu_used", "12.5")
			assertState(t, acu, "acu_remaining", evidence.ValueUnknown)
			for _, id := range []string{"prompt_credits", "flow_credits", "flex_credits"} {
				assertState(t, findWindow(t, observation, id), id+"_remaining", evidence.ValueUnknown)
			}
			assertState(t, findWindow(t, observation, "prompt_credits"), "prompt_credits_limit", evidence.ValueUnknown)
			assertState(t, findWindow(t, observation, "flow_credits"), "flow_credits_limit", evidence.ValueUnknown)
			// Missing used with an unsupported negative remaining is unknown, not not_applicable.
			assertState(t, findWindow(t, observation, "flow_credits"), "flow_credits_used", evidence.ValueUnknown)
			assertState(t, findWindow(t, observation, "flex_credits"), "flex_credits_used", evidence.ValueUnknown)
			assertLimit(t, findWindow(t, observation, "prompt_credits"), "prompt_credits_used", "10")
			// Unrelated valid windows survive.
			assertLimit(t, findWindow(t, observation, "daily"), "daily_remaining", "80")
			assertLimit(t, findWindow(t, observation, "weekly"), "weekly_remaining", "60")
		})
	}
}

func TestNormalize_eachUnsupportedNegativeFieldAloneMarksPartial(t *testing.T) {
	for _, test := range []struct {
		name   string
		fields string
		window string
		limit  string
	}{
		{name: "acu limit", fields: `"acuConsumed":"1","acuLimit":-2`, window: "acu", limit: "acu_remaining"},
		{name: "prompt remaining", fields: `"usedPromptCredits":"1","availablePromptCredits":-2`, window: "prompt_credits", limit: "prompt_credits_remaining"},
		{name: "flow remaining", fields: `"usedFlowCredits":"1","availableFlowCredits":-0.5`, window: "flow_credits", limit: "flow_credits_remaining"},
		{name: "flex remaining", fields: `"usedFlexCredits":"1","availableFlexCredits":-2`, window: "flex_credits", limit: "flex_credits_remaining"},
		{name: "monthly prompt limit", fields: `"usedPromptCredits":"1","availablePromptCredits":"5","planInfo":{"monthlyPromptCredits":-2}`, window: "prompt_credits", limit: "prompt_credits_limit"},
		{name: "monthly flow limit", fields: `"usedFlowCredits":"1","availableFlowCredits":"5","planInfo":{"monthlyFlowCredits":-0.5}`, window: "flow_credits", limit: "flow_credits_limit"},
	} {
		t.Run(test.name, func(t *testing.T) {
			observation := normalizeSentinelPayload(t, test.fields)

			if observation.Outcome != evidence.OutcomePartial {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			assertState(t, findWindow(t, observation, test.window), test.limit, evidence.ValueUnknown)
		})
	}
}

func TestNormalize_negativeUsedRemainsUnknown(t *testing.T) {
	observation := normalizeSentinelPayload(t, `"acuConsumed":-1,"acuLimit":"50","usedPromptCredits":-1,"availablePromptCredits":-1,"usedFlowCredits":-2,"availableFlowCredits":"5"`)

	if observation.Outcome != evidence.OutcomePartial {
		t.Fatalf("outcome=%q", observation.Outcome)
	}
	acu := findWindow(t, observation, "acu")
	assertState(t, acu, "acu_used", evidence.ValueUnknown)
	assertState(t, acu, "acu_remaining", evidence.ValueUnknown)
	prompt := findWindow(t, observation, "prompt_credits")
	assertState(t, prompt, "prompt_credits_used", evidence.ValueUnknown)
	assertState(t, prompt, "prompt_credits_remaining", evidence.ValueUnlimited)
	flow := findWindow(t, observation, "flow_credits")
	assertState(t, flow, "flow_credits_used", evidence.ValueUnknown)
	assertLimit(t, flow, "flow_credits_remaining", "5")
}

func TestNormalize_nearSentinelNegativeAllowanceIsNotUnlimited(t *testing.T) {
	for _, value := range []string{`-1.00000000000000001`, `"-1.00000000000000001"`, `-0.99999999999999999`, `"-0.99999999999999999"`} {
		t.Run(value, func(t *testing.T) {
			observation := normalizeSentinelPayload(t, fmt.Sprintf(`"availableFlowCredits":%s`, value))

			if observation.Outcome != evidence.OutcomePartial {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			flow := findWindow(t, observation, "flow_credits")
			assertState(t, flow, "flow_credits_remaining", evidence.ValueUnknown)
			assertState(t, flow, "flow_credits_used", evidence.ValueUnknown)
			assertLimit(t, findWindow(t, observation, "weekly"), "weekly_remaining", "60")
		})
	}
}

func TestNormalize_negativeDecimalUnderflowRemainsUnsupported(t *testing.T) {
	for _, value := range []string{`-1e-400`, `"-1e-400"`} {
		for _, test := range []struct {
			name      string
			fields    string
			unknown   string
			defined   string
			definedTo string
		}{
			{name: "used", fields: `"usedFlowCredits":%s,"availableFlowCredits":"5"`, unknown: "flow_credits_used", defined: "flow_credits_remaining", definedTo: "5"},
			{name: "remaining", fields: `"usedFlowCredits":"1","availableFlowCredits":%s`, unknown: "flow_credits_remaining", defined: "flow_credits_used", definedTo: "1"},
		} {
			t.Run(value+"/"+test.name, func(t *testing.T) {
				observation := normalizeSentinelPayload(t, fmt.Sprintf(test.fields, value))

				if observation.Outcome != evidence.OutcomePartial {
					t.Fatalf("outcome=%q", observation.Outcome)
				}
				flow := findWindow(t, observation, "flow_credits")
				assertState(t, flow, test.unknown, evidence.ValueUnknown)
				assertLimit(t, flow, test.defined, test.definedTo)
			})
		}
	}
}

func TestNormalize_positiveDecimalUnderflowIsNotMeasuredZero(t *testing.T) {
	for _, value := range []string{`1e-400`, `"1e-400"`} {
		t.Run(value, func(t *testing.T) {
			observation := normalizeSentinelPayload(t, fmt.Sprintf(`"usedFlowCredits":"1","availableFlowCredits":%s`, value))

			if observation.Outcome != evidence.OutcomePartial {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			flow := findWindow(t, observation, "flow_credits")
			assertState(t, flow, "flow_credits_remaining", evidence.ValueUnknown)
			assertLimit(t, flow, "flow_credits_used", "1")
		})
	}
}

func TestNormalize_overflowingCreditFieldOnlyMarksThatWindowPartial(t *testing.T) {
	for _, value := range []string{`-1e309`, `"-1e309"`, `1e309`, `"1e309"`} {
		t.Run(value, func(t *testing.T) {
			observation := normalizeSentinelPayload(t, fmt.Sprintf(`"usedFlowCredits":"1","availableFlowCredits":%s`, value))

			if observation.Outcome != evidence.OutcomePartial {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			flow := findWindow(t, observation, "flow_credits")
			assertState(t, flow, "flow_credits_remaining", evidence.ValueUnknown)
			assertLimit(t, flow, "flow_credits_used", "1")
			assertLimit(t, findWindow(t, observation, "weekly"), "weekly_remaining", "60")
		})
	}
}

func TestNormalize_exactNegativeZeroRemainsZero(t *testing.T) {
	for _, value := range []string{`-0`, `"-0"`, `0`, `"0"`} {
		t.Run(value, func(t *testing.T) {
			observation := normalizeSentinelPayload(t, fmt.Sprintf(`"usedFlowCredits":%[1]s,"availableFlowCredits":%[1]s`, value))

			if observation.Outcome != evidence.OutcomeComplete {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			flow := findWindow(t, observation, "flow_credits")
			assertState(t, flow, "flow_credits_used", evidence.ValueZero)
			assertState(t, flow, "flow_credits_remaining", evidence.ValueZero)
		})
	}
}

func TestSourceNumber_rejectsNonFiniteValues(t *testing.T) {
	for _, value := range []string{`NaN`, `Inf`, `-Inf`, `"NaN"`, `"Inf"`, `"-Inf"`} {
		t.Run(value, func(t *testing.T) {
			var payload struct {
				Number *sourceNumber `json:"number"`
			}
			if err := json.Unmarshal([]byte(`{"number":`+value+`}`), &payload); err == nil {
				t.Fatalf("%s decoded without error", value)
			}
		})
	}
}

func normalizePercentagePayload(t *testing.T, percentage string) (evidence.Observation, error) {
	t.Helper()
	var payload statusResponse
	body := fmt.Sprintf(`{"userStatus":{"userId":"user-test","planStatus":{"dailyQuotaRemainingPercent":%s,"dailyQuotaResetAtUnix":"1790064000","weeklyQuotaRemainingPercent":60,"weeklyQuotaResetAtUnix":"1790496000"}}}`, percentage)
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	return normalize(&payload, "", testNow)
}

func TestNormalize_positivePercentageUnderflowPreservesUnrelatedWindows(t *testing.T) {
	for _, value := range []string{`1e-400`, `"1e-400"`, `1e-999999999999999999999999`} {
		t.Run(value, func(t *testing.T) {
			observation, err := normalizePercentagePayload(t, value)
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			if observation.Outcome != evidence.OutcomeComplete {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			assertState(t, findWindow(t, observation, "daily"), "daily_remaining", evidence.ValueZero)
			assertLimit(t, findWindow(t, observation, "weekly"), "weekly_remaining", "60")
		})
	}
}

func TestNormalize_percentageUpperBoundaryUsesExactSourceDecimal(t *testing.T) {
	for _, value := range []string{`100`, `100.0`, `"100"`, `1e2`, `1000e-1`, `99.99999999999999999`, `"99.99999999999999999"`} {
		t.Run(value, func(t *testing.T) {
			observation, err := normalizePercentagePayload(t, value)
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			if observation.Outcome != evidence.OutcomeComplete {
				t.Fatalf("outcome=%q", observation.Outcome)
			}
			assertState(t, findWindow(t, observation, "daily"), "daily_remaining", evidence.ValueDefined)
			assertLimit(t, findWindow(t, observation, "weekly"), "weekly_remaining", "60")
		})
	}
}

func TestNormalize_percentageZeroSpellingsPass(t *testing.T) {
	for _, value := range []string{`0`, `"0"`, `-0`, `"-0"`} {
		t.Run(value, func(t *testing.T) {
			observation, err := normalizePercentagePayload(t, value)
			if err != nil {
				t.Fatalf("normalize: %v", err)
			}
			assertState(t, findWindow(t, observation, "daily"), "daily_remaining", evidence.ValueZero)
		})
	}
}

func TestNormalize_outOfRangePercentageSpellingsFail(t *testing.T) {
	for _, value := range []string{`-1e-400`, `"-1e-400"`, `-1`, `"-1"`, `-1e309`, `"-1e309"`, `1e309`, `"1e309"`, `1e999999999999999999999999`, `100.00000000000000001`, `"100.00000000000000001"`, `10000000000000000001e-17`} {
		t.Run(value, func(t *testing.T) {
			_, err := normalizePercentagePayload(t, value)
			if err == nil || err.Error() != "Devin quota percent is outside 0 through 100" {
				t.Fatalf("err=%v", err)
			}
		})
	}
}
