package codex

import (
	json "encoding/json/v2"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/evidence"
)

func normalizeControlFixture(t *testing.T, body string) evidence.Observation {
	t.Helper()
	var raw usageResponse
	unmarshalUsageFixture(t, body, &raw)
	observation, err := normalize(raw, "acct-test", time.Unix(1_773_000_000, 0).UTC())
	if err != nil {
		t.Fatalf("normalize() error = %v", err)
	}
	return observation
}

func unmarshalUsageFixture(t *testing.T, body string, target *usageResponse) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), target); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
}

func controlObservation(t *testing.T, credits string) evidence.Observation {
	t.Helper()
	body := `{"account_id":"acct-test","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":20,"limit_window_seconds":604800},"secondary_window":null}`
	if credits != "" {
		body += `,` + credits
	}
	body += `}`
	return normalizeControlFixture(t, body)
}

func requireControl(t *testing.T, observation evidence.Observation) *evidence.AvailabilityControls {
	t.Helper()
	if observation.Controls == nil {
		t.Fatal("controls are nil")
	}
	return observation.Controls
}

func TestNormalizeCreditAvailabilityControls(t *testing.T) {
	t.Run("positive balance with omitted controls", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"balance":"7"}`)
		controls := requireControl(t, observation)
		if controls.CreditsHasCredits != evidence.ControlUnknown || controls.CreditsUnlimited != evidence.ControlUnknown || controls.SpendControlReached != evidence.ControlUnknown {
			t.Fatalf("controls = %+v, want unknown omitted controls", controls)
		}
		credits := findControlWindow(t, observation, "credits")
		if credits.Limits[0].Value.Amount == nil || credits.Limits[0].Value.Amount.String() != "7" {
			t.Fatalf("credits balance = %+v, want native 7", credits.Limits[0].Value)
		}
		if observation.Outcome != evidence.OutcomeComplete || len(observation.Failures) != 0 {
			t.Fatalf("outcome = %s failures=%+v, want complete", observation.Outcome, observation.Failures)
		}
	})

	t.Run("reached spend control stays visible with positive balance", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"has_credits":true,"unlimited":false,"balance":"7"},"spend_control":{"reached":true}`)
		controls := requireControl(t, observation)
		if controls.CreditsHasCredits != evidence.ControlTrue || controls.CreditsUnlimited != evidence.ControlFalse || controls.SpendControlReached != evidence.ControlTrue {
			t.Fatalf("controls = %+v", controls)
		}
		if got := findControlWindow(t, observation, "credits").Limits[0].Value.Amount; got == nil || got.String() != "7" {
			t.Fatalf("balance = %+v, want preserved positive balance", got)
		}
	})

	t.Run("unlimited balance", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"has_credits":true,"unlimited":true,"balance":"7"}`)
		controls := requireControl(t, observation)
		if controls.CreditsUnlimited != evidence.ControlTrue || findControlWindow(t, observation, "credits").Limits[0].Value.State != evidence.ValueUnlimited {
			t.Fatalf("unlimited controls/window = %+v %+v", controls, findControlWindow(t, observation, "credits"))
		}
	})

	t.Run("zero credits", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"has_credits":false,"unlimited":false,"balance":"0"},"spend_control":{"reached":false}`)
		controls := requireControl(t, observation)
		if controls.CreditsHasCredits != evidence.ControlFalse || controls.SpendControlReached != evidence.ControlFalse || findControlWindow(t, observation, "credits").Limits[0].Value.State != evidence.ValueZero {
			t.Fatalf("zero controls/window = %+v %+v", controls, findControlWindow(t, observation, "credits"))
		}
	})

	t.Run("upstream has_credits false preserves positive balance", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"has_credits":false,"balance":"25"}`)
		controls := requireControl(t, observation)
		window := findControlWindow(t, observation, "credits")
		if observation.Outcome != evidence.OutcomeComplete || controls.CreditsHasCredits != evidence.ControlFalse || window.Limits[0].Value.Amount == nil || window.Limits[0].Value.Amount.String() != "25" {
			t.Fatalf("outcome/controls/window = %s %+v %+v", observation.Outcome, controls, window.Limits[0].Value)
		}
	})

	t.Run("upstream has_credits false preserves unlimited", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"has_credits":false,"unlimited":true}`)
		controls := requireControl(t, observation)
		window := findControlWindow(t, observation, "credits")
		if observation.Outcome != evidence.OutcomeComplete || controls.CreditsHasCredits != evidence.ControlFalse || controls.CreditsUnlimited != evidence.ControlTrue || window.Limits[0].Value.State != evidence.ValueUnlimited {
			t.Fatalf("outcome/controls/window = %s %+v %+v", observation.Outcome, controls, window.Limits[0].Value)
		}
	})

	t.Run("genuine zero decimal forms remain zero", func(t *testing.T) {
		for _, balance := range []string{`"0"`, `"0.0"`, `"0e5"`, `"-0"`, `"-0.0"`, `0`} {
			observation := controlObservation(t, `"credits":{"balance":`+balance+`}`)
			window := findControlWindow(t, observation, "credits")
			if observation.Outcome != evidence.OutcomeComplete || window.Limits[0].Value.State != evidence.ValueZero {
				t.Fatalf("balance %s outcome/window = %s %+v", balance, observation.Outcome, window.Limits[0].Value)
			}
		}
	})

	t.Run("missing credit section", func(t *testing.T) {
		observation := controlObservation(t, "")
		for _, window := range observation.Windows {
			if window.ID == "credits" {
				t.Fatal("missing credit section synthesized a credits window")
			}
		}
		controls := requireControl(t, observation)
		if controls.CreditsHasCredits != evidence.ControlUnknown || controls.RateLimitAllowed != evidence.ControlTrue || controls.RateLimitLimitReached != evidence.ControlFalse {
			t.Fatalf("controls = %+v", controls)
		}
	})

	t.Run("null credit fields stay unknown without partial outcome", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"has_credits":null,"unlimited":null,"balance":null},"spend_control":{"reached":null}`)
		controls := requireControl(t, observation)
		if controls.CreditsHasCredits != evidence.ControlUnknown || controls.CreditsUnlimited != evidence.ControlUnknown || controls.SpendControlReached != evidence.ControlUnknown || observation.Outcome != evidence.OutcomeComplete {
			t.Fatalf("null controls/outcome = %+v %s", controls, observation.Outcome)
		}
	})
}

func TestNormalizeCreditControlMalformedAndContradictoryEvidenceIsPartial(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "malformed balance type", body: `"credits":{"has_credits":true,"unlimited":false,"balance":{"nested":true}}`},
		{name: "negative balance", body: `"credits":{"has_credits":true,"unlimited":false,"balance":"-1"}`},
		{name: "malformed has_credits type", body: `"credits":{"has_credits":"true","unlimited":false,"balance":"7"}`},
		{name: "malformed unlimited type", body: `"credits":{"has_credits":true,"unlimited":1,"balance":"7"}`},
		{name: "malformed spend control", body: `"credits":{"balance":"7"},"spend_control":{"reached":"true"}`},
		{name: "negative quoted decimal underflow", body: `"credits":{"balance":"-1e-400"}`},
		{name: "negative unquoted decimal underflow", body: `"credits":{"balance":-1e-400}`},
		{name: "positive decimal underflow", body: `"credits":{"balance":"1e-400"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			observation := controlObservation(t, test.body)
			if observation.Outcome != evidence.OutcomePartial || len(observation.Failures) != 1 || observation.Failures[0].Scope != "codex_credit_controls" {
				t.Fatalf("outcome/failures = %s %+v", observation.Outcome, observation.Failures)
			}
			weekly := findControlWindow(t, observation, "weekly")
			if weekly.Limits[1].Value.Amount == nil || weekly.Limits[1].Value.Amount.String() != "80" {
				t.Fatalf("weekly = %+v, want unrelated valid window preserved", weekly)
			}
			credits := findControlWindow(t, observation, "credits")
			switch test.name {
			case "malformed spend control":
				if credits.Limits[0].Value.Amount == nil || credits.Limits[0].Value.Amount.String() != "7" || observation.Controls.SpendControlReached != evidence.ControlUnknown {
					t.Fatalf("spend-control partial evidence = %+v %+v, want valid balance preserved and control unknown", credits.Limits[0].Value, observation.Controls)
				}
			case "malformed has_credits type", "malformed unlimited type":
				if credits.Limits[0].Value.Amount == nil || credits.Limits[0].Value.Amount.String() != "7" {
					t.Fatalf("credit partial evidence = %+v, want valid unrelated balance preserved", credits.Limits[0].Value)
				}
			default:
				if credits.Limits[0].Value.State != evidence.ValueUnknown {
					t.Fatalf("credits state = %s, want affected evidence unknown", credits.Limits[0].Value.State)
				}
			}
		})
	}
}

func TestNormalizeRateLimitControls(t *testing.T) {
	t.Run("source proven type", func(t *testing.T) {
		observation := normalizeControlFixture(t, `{"account_id":"acct-test","rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":20,"limit_window_seconds":604800},"secondary_window":null},"rate_limit_reached_type":{"type":"workspace_owner_credits_depleted"}}`)
		controls := requireControl(t, observation)
		if observation.Outcome != evidence.OutcomeComplete || !controls.RateLimitReachedTypeSet || controls.RateLimitReachedType != "workspace_owner_credits_depleted" {
			t.Fatalf("reached type outcome/controls = %s %+v", observation.Outcome, controls)
		}
	})

	t.Run("contradictory allowed and reached", func(t *testing.T) {
		observation := normalizeControlFixture(t, `{"account_id":"acct-test","rate_limit":{"allowed":true,"limit_reached":true,"primary_window":{"used_percent":20,"limit_window_seconds":604800},"secondary_window":null}}`)
		controls := requireControl(t, observation)
		if observation.Outcome != evidence.OutcomePartial || controls.RateLimitAllowed != evidence.ControlUnknown || controls.RateLimitLimitReached != evidence.ControlUnknown {
			t.Fatalf("contradictory outcome/controls = %s %+v", observation.Outcome, controls)
		}
		if got := findControlWindow(t, observation, "weekly").Limits[1].Value.Amount; got == nil || got.String() != "80" {
			t.Fatalf("weekly = %+v, want valid window preserved", got)
		}
	})

	t.Run("malformed allowed", func(t *testing.T) {
		observation := normalizeControlFixture(t, `{"account_id":"acct-test","rate_limit":{"allowed":"true","limit_reached":false,"primary_window":{"used_percent":20,"limit_window_seconds":604800},"secondary_window":null}}`)
		controls := requireControl(t, observation)
		if observation.Outcome != evidence.OutcomePartial || controls.RateLimitAllowed != evidence.ControlUnknown || controls.RateLimitLimitReached != evidence.ControlFalse {
			t.Fatalf("malformed outcome/controls = %s %+v", observation.Outcome, controls)
		}
	})
}

func TestNormalizeRateLimitReachedTypeConsistency(t *testing.T) {
	rateFixture := func(rateFields, extra string) string {
		return `{"account_id":"acct-test","rate_limit":{` + rateFields + `,"primary_window":{"used_percent":40,"limit_window_seconds":18000},"secondary_window":null}` + extra + `}`
	}
	reachedType := `,"rate_limit_reached_type":{"type":"rate_limit_reached"}`

	t.Run("false limit contradicts reached type", func(t *testing.T) {
		observation := normalizeControlFixture(t, rateFixture(`"allowed":false,"limit_reached":false`, reachedType+`,"credits":{"has_credits":true,"unlimited":true}`))
		controls := requireControl(t, observation)
		if observation.Outcome != evidence.OutcomePartial || len(observation.Failures) != 1 || observation.Failures[0].Scope != "codex_credit_controls" {
			t.Fatalf("outcome/failures = %s %+v", observation.Outcome, observation.Failures)
		}
		if controls.RateLimitReachedTypeSet || controls.RateLimitLimitReached != evidence.ControlUnknown || controls.RateLimitAllowed != evidence.ControlFalse {
			t.Fatalf("contradictory controls = %+v", controls)
		}
		if controls.CreditsUnlimited != evidence.ControlTrue || findControlWindow(t, observation, "credits").Limits[0].Value.State != evidence.ValueUnlimited {
			t.Fatalf("independent unlimited credit evidence = %+v %+v", controls, findControlWindow(t, observation, "credits").Limits[0].Value)
		}
		if len(findControlWindow(t, observation, "five_hour").Metadata.SourceIdentifiers) != 1 {
			t.Fatalf("independent primary window metadata = %+v", findControlWindow(t, observation, "five_hour").Metadata)
		}
	})

	t.Run("allowed true contradicts reached type", func(t *testing.T) {
		observation := normalizeControlFixture(t, rateFixture(`"allowed":true`, reachedType))
		controls := requireControl(t, observation)
		if observation.Outcome != evidence.OutcomePartial || controls.RateLimitReachedTypeSet || controls.RateLimitAllowed != evidence.ControlUnknown || controls.RateLimitLimitReached != evidence.ControlUnknown {
			t.Fatalf("contradictory outcome/controls = %s %+v", observation.Outcome, controls)
		}
	})

	t.Run("missing limit permits reached type", func(t *testing.T) {
		observation := normalizeControlFixture(t, rateFixture(`"allowed":false`, reachedType+`,"credits":{"has_credits":true,"unlimited":true}`))
		controls := requireControl(t, observation)
		if observation.Outcome != evidence.OutcomeComplete || !controls.RateLimitReachedTypeSet || controls.RateLimitReachedType != "rate_limit_reached" || controls.RateLimitLimitReached != evidence.ControlUnknown {
			t.Fatalf("consistent outcome/controls = %s %+v", observation.Outcome, controls)
		}
		if controls.CreditsUnlimited != evidence.ControlTrue || findControlWindow(t, observation, "credits").Limits[0].Value.State != evidence.ValueUnlimited {
			t.Fatalf("independent unlimited credit evidence = %+v %+v", controls, findControlWindow(t, observation, "credits").Limits[0].Value)
		}
	})
}

func TestNormalizeCreditControlBoundaryShapes(t *testing.T) {
	t.Run("malformed credit section type", func(t *testing.T) {
		observation := normalizeControlFixture(t, `{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":20,"limit_window_seconds":604800},"secondary_window":null},"credits":["not","an","object"]}`)
		if observation.Outcome != evidence.OutcomePartial || findControlWindow(t, observation, "credits").Limits[0].Value.State != evidence.ValueUnknown {
			t.Fatalf("malformed section outcome/window = %s %+v", observation.Outcome, findControlWindow(t, observation, "credits"))
		}
	})

	t.Run("unrecognized fields do not become evidence", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"has_credits":true,"unlimited":false,"balance":"7","extra_usage_enabled":true,"spending_allowed":true,"spend_cap":false}`)
		controls := requireControl(t, observation)
		if controls.CreditsHasCredits != evidence.ControlTrue || controls.ExtraUsageEnabled != evidence.ControlUnknown || controls.SpendCapStatus != evidence.ControlUnknown || observation.Outcome != evidence.OutcomeComplete {
			t.Fatalf("controls/outcome = %+v %s", controls, observation.Outcome)
		}
	})

	t.Run("empty credits section has no v1 window", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{}`)
		for _, window := range observation.Windows {
			if window.ID == "credits" {
				t.Fatalf("empty credits emitted window: %+v", window)
			}
		}
		if observation.Outcome != evidence.OutcomeComplete {
			t.Fatalf("outcome=%s", observation.Outcome)
		}
	})

	t.Run("control-only credits section has no v1 window but preserves control", func(t *testing.T) {
		observation := controlObservation(t, `"credits":{"has_credits":true}`)
		for _, window := range observation.Windows {
			if window.ID == "credits" {
				t.Fatalf("control-only credits emitted window: %+v", window)
			}
		}
		if observation.Outcome != evidence.OutcomeComplete || observation.Controls.CreditsHasCredits != evidence.ControlTrue {
			t.Fatalf("outcome/controls=%s %+v", observation.Outcome, observation.Controls)
		}
	})

	t.Run("camel rate limit alias controls remain unknown", func(t *testing.T) {
		observation := normalizeControlFixture(t, `{"account_id":"acct-test","rateLimits":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":20,"limit_window_seconds":604800},"secondary_window":null}}`)
		controls := requireControl(t, observation)
		if controls.RateLimitAllowed != evidence.ControlUnknown || controls.RateLimitLimitReached != evidence.ControlUnknown || observation.Outcome != evidence.OutcomeComplete {
			t.Fatalf("alias controls/outcome = %+v %s", controls, observation.Outcome)
		}
	})
}

func findControlWindow(t *testing.T, observation evidence.Observation, id evidence.WindowID) evidence.Window {
	t.Helper()
	for _, window := range observation.Windows {
		if window.ID == id {
			return window
		}
	}
	t.Fatalf("window %s missing in %+v", id, observation.Windows)
	return evidence.Window{}
}
