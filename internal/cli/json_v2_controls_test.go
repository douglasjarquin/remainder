package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/codex"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func controlCLIObservation(now time.Time) evidence.Observation {
	observation := publishedFixtureObservation(now)
	observation.Windows[0].Metadata = &evidence.WindowMetadata{SourceIdentifiers: []string{"rate_limit.secondary_window"}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}
	amount := evidence.JSONNumber("7")
	observation.Windows = append(observation.Windows, evidence.Window{ID: "credits", Scope: evidence.ScopeAccount, Unit: "credits", Limits: []evidence.Limit{{ID: "credits_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: &evidence.WindowMetadata{SourceIdentifiers: []string{"credits"}, Category: evidence.WindowCategoryBalance, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}})
	observation.Controls = &evidence.AvailabilityControls{CreditsHasCredits: evidence.ControlTrue, CreditsUnlimited: evidence.ControlFalse, SpendControlReached: evidence.ControlTrue, RateLimitAllowed: evidence.ControlFalse, RateLimitLimitReached: evidence.ControlTrue, RateLimitReachedType: "workspace_owner_credits_depleted", RateLimitReachedTypeSet: true, ExtraUsageEnabled: evidence.ControlUnknown, SpendCapStatus: evidence.ControlUnknown}
	return observation
}

func TestExecuteJSONV2_availabilityControlsRoundTripThroughCache(t *testing.T) {
	now := fixedCLINow()
	output := runRoundTrippedV2Fixture(t, now, controlCLIObservation(now))
	envelope := decodeV2Raw(t, output)
	metadata := envelope["observation_metadata"].([]any)[0].(map[string]any)
	controls, ok := metadata["availability_controls"].(map[string]any)
	if !ok {
		t.Fatalf("availability controls missing: %v", metadata)
	}
	want := map[string]any{"credits_has_credits": "true", "credits_unlimited": "false", "spend_control_reached": "true", "rate_limit_allowed": "false", "rate_limit_limit_reached": "true", "rate_limit_reached_type": "workspace_owner_credits_depleted"}
	for key, value := range want {
		if controls[key] != value {
			t.Fatalf("controls[%s]=%v want %v in %v", key, controls[key], value, controls)
		}
	}
	sources, ok := controls["source_identifiers"].([]any)
	if !ok || len(sources) != 6 {
		t.Fatalf("control source identifiers=%v", controls["source_identifiers"])
	}
	for index, wantSource := range []string{"credits.has_credits", "credits.unlimited", "spend_control.reached", "rate_limit.allowed", "rate_limit.limit_reached", "rate_limit_reached_type.type"} {
		if sources[index] != wantSource {
			t.Fatalf("source identifier %d=%v want %s", index, sources[index], wantSource)
		}
	}
	applicability := controls["applicability"].(map[string]any)
	if applicability["kind"] != "unknown" || applicability["execution"] != "unknown" {
		t.Fatalf("control applicability=%v", applicability)
	}
	if controls["extra_usage_enabled"] != "unknown" || controls["spend_cap_status"] != "unknown" {
		t.Fatalf("unsupported semantics were fabricated: %v", controls)
	}
	if strings.Contains(output, "spending_allowed") {
		t.Fatalf("output invented spending permission: %s", output)
	}
}

func TestExecuteJSONV2_legacyCodexCacheReportsUnknownControls(t *testing.T) {
	now := fixedCLINow()
	output := runLegacyV2Fixture(t, now, publishedFixtureObservation(now))
	envelope := decodeV2Raw(t, output)
	controls := envelope["observation_metadata"].([]any)[0].(map[string]any)["availability_controls"].(map[string]any)
	for _, key := range []string{"credits_has_credits", "credits_unlimited", "spend_control_reached", "rate_limit_allowed", "rate_limit_limit_reached"} {
		if controls[key] != "unknown" {
			t.Fatalf("legacy control %s=%v want unknown", key, controls[key])
		}
	}
	if _, exists := controls["rate_limit_reached_type"]; exists {
		t.Fatalf("legacy cache synthesized reached type: %v", controls)
	}
	if _, exists := controls["source_identifiers"]; exists {
		t.Fatalf("legacy cache synthesized control provenance: %v", controls)
	}
}

func TestExecuteJSONV2_partialControlEvidenceKeepsUnrelatedWindows(t *testing.T) {
	now := fixedCLINow()
	observation := controlCLIObservation(now)
	observation.Outcome = evidence.OutcomePartial
	observation.Failures = []evidence.Failure{{Scope: "codex_credit_controls", Message: "credit availability or spending-control evidence is malformed or contradictory"}}
	observation.Controls.CreditsHasCredits = evidence.ControlUnknown
	observation.Controls.CreditsUnlimited = evidence.ControlUnknown
	adapter := &fixtureAdapter{observation: observation}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	if code != 3 {
		t.Fatalf("code=%d stdout=%q stderr=%q, want honest partial exit", code, stdout.String(), stderr.String())
	}
	envelope := decodeV2Raw(t, stdout.String())
	if envelope["outcome"] != "partial" {
		t.Fatalf("outcome=%v", envelope["outcome"])
	}
	diagnostics := envelope["diagnostics"].([]any)
	if len(diagnostics) != 1 || diagnostics[0].(map[string]any)["scope"] != "codex_credit_controls" {
		t.Fatalf("diagnostics=%v", diagnostics)
	}
	controls := envelope["observation_metadata"].([]any)[0].(map[string]any)["availability_controls"].(map[string]any)
	if controls["credits_has_credits"] != "unknown" || controls["spend_control_reached"] != "true" {
		t.Fatalf("partial controls=%v", controls)
	}
	if !strings.Contains(stdout.String(), `"id":"weekly_remaining","field":"remaining","state":"defined","amount":80`) {
		t.Fatalf("unrelated weekly window missing: %s", stdout.String())
	}
}

func TestCodexControlledSource_creditControlsAndV1Compatibility(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"account_id":"acct-test","rate_limit":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":40,"limit_window_seconds":18000},"secondary_window":null},"credits":{"has_credits":true,"unlimited":false,"balance":"7"},"spend_control":{"reached":false},"rate_limit_reached_type":{"type":"rate_limit_reached"}}`)
	}))
	defer server.Close()
	adapter := codex.New(codex.Options{AuthFile: writeCLIAuth(t), Endpoints: []string{server.URL}, Client: server.Client(), Timeout: time.Second})

	var scalar, scalarErr bytes.Buffer
	code := ExecuteWithAdapter(t.Context(), []string{"value", "--provider", "codex", "--profile", "default", "--window", "credits", "--field", "remaining"}, &scalar, &scalarErr, "test", adapter)
	if code != 0 || scalar.String() != "7\n" || scalarErr.Len() != 0 {
		t.Fatalf("scalar result: code=%d stdout=%q stderr=%q", code, scalar.String(), scalarErr.String())
	}

	var jsonV1, jsonV1Err bytes.Buffer
	code = ExecuteWithAdapter(t.Context(), []string{"--provider", "codex", "--profile", "default", "--format", "json"}, &jsonV1, &jsonV1Err, "test", adapter)
	if code != 0 || !strings.Contains(jsonV1.String(), `"id":"credits_remaining","field":"remaining","state":"defined","amount":7`) || strings.Contains(jsonV1.String(), "availability_controls") || jsonV1Err.Len() != 0 {
		t.Fatalf("json v1 result: code=%d stdout=%q stderr=%q", code, jsonV1.String(), jsonV1Err.String())
	}

	var jsonV2, jsonV2Err bytes.Buffer
	code = ExecuteWithAdapter(t.Context(), []string{"--provider", "codex", "--profile", "default", "--format", "json-v2"}, &jsonV2, &jsonV2Err, "test", adapter)
	if code != 0 || jsonV2Err.Len() != 0 {
		t.Fatalf("json v2 result: code=%d stdout=%q stderr=%q", code, jsonV2.String(), jsonV2Err.String())
	}
	for _, want := range []string{`"credits_has_credits":"true"`, `"credits_unlimited":"false"`, `"spend_control_reached":"false"`, `"rate_limit_allowed":"false"`, `"rate_limit_limit_reached":"true"`, `"rate_limit_reached_type":"rate_limit_reached"`} {
		if !strings.Contains(jsonV2.String(), want) {
			t.Fatalf("json v2 missing %s: %s", want, jsonV2.String())
		}
	}
	if strings.Contains(jsonV2.String(), "spending_allowed") {
		t.Fatalf("json v2 invented spending permission: %s", jsonV2.String())
	}
}

func TestExecuteJSONV2_refreshedControlsPersistAcrossCacheOnly(t *testing.T) {
	now := fixedCLINow()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := v2FixtureBinding()
	initial := controlCLIObservation(now.Add(-time.Minute))
	initial.Controls.CreditsHasCredits = evidence.ControlFalse
	if _, err := store.Put(t.Context(), binding, initial); err != nil {
		t.Fatal(err)
	}
	refreshed := controlCLIObservation(now)
	source := &v2FixtureNativeSource{binding: binding, observation: refreshed}
	adapter := runtimeAdapter{codex: source, newStore: func() (*cache.Store, error) { return store, nil }}
	args := []string{"--provider=codex", "--profile=default", "--format=json-v2", "--refresh"}
	var liveOut, liveErr bytes.Buffer
	liveCode := executeWithAdapterAt(t.Context(), args, &liveOut, &liveErr, "test", now, adapter)
	var cacheOut, cacheErr bytes.Buffer
	cacheCode := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2", "--cache=only"}, &cacheOut, &cacheErr, "test", now, adapter)
	if liveCode != 0 || cacheCode != 0 || source.calls != 1 || liveErr.Len() != 0 || cacheErr.Len() != 0 {
		t.Fatalf("live=%d cached=%d calls=%d liveErr=%q cacheErr=%q", liveCode, cacheCode, source.calls, liveErr.String(), cacheErr.String())
	}
	liveEnvelope := decodeV2Raw(t, liveOut.String())
	envelope := decodeV2Raw(t, cacheOut.String())
	if !reflect.DeepEqual(liveEnvelope["observation_metadata"], envelope["observation_metadata"]) {
		t.Fatalf("refresh/cache metadata mismatch\nlive: %v\ncache: %v", liveEnvelope["observation_metadata"], envelope["observation_metadata"])
	}
	metadata := envelope["observation_metadata"].([]any)[0].(map[string]any)
	if metadata["observed_at"] != "2026-09-09T16:00:00Z" {
		t.Fatalf("cached observed_at=%v want refreshed observation time", metadata["observed_at"])
	}
	controls := metadata["availability_controls"].(map[string]any)
	if controls["credits_has_credits"] != "true" || controls["spend_control_reached"] != "true" {
		t.Fatalf("cached controls=%v", controls)
	}
}

func TestCodexControlledSource_hasCreditsFalseUpstreamCompatibility(t *testing.T) {
	for _, test := range []struct {
		name     string
		credits  string
		scalar   string
		v1Needle string
		v2Needle string
	}{
		{name: "positive balance", credits: `"has_credits":false,"balance":"25"`, scalar: "25\n", v1Needle: `"id":"credits_remaining","field":"remaining","state":"defined","amount":25`, v2Needle: `"credits_has_credits":"false"`},
		{name: "unlimited", credits: `"has_credits":false,"unlimited":true`, scalar: "unlimited\n", v1Needle: `"id":"credits_remaining","field":"remaining","state":"unlimited"`, v2Needle: `"credits_unlimited":"true"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := fixedCLINow()
			body := `{"account_id":"acct-test","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":40,"limit_window_seconds":18000},"secondary_window":null},"credits":{` + test.credits + `}}`
			adapter, _, _, _ := sourceBindingCodexAdapterWithResponse(t, now, "synthetic-secret", body)

			var scalar, scalarErr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), []string{"value", "--provider", "codex", "--profile", "default", "--window", "credits", "--field", "remaining"}, &scalar, &scalarErr, "test", now, adapter)
			if code != 0 || scalar.String() != test.scalar || scalarErr.Len() != 0 {
				t.Fatalf("scalar result: code=%d stdout=%q stderr=%q", code, scalar.String(), scalarErr.String())
			}

			var jsonV1, jsonV1Err bytes.Buffer
			code = executeWithAdapterAt(t.Context(), []string{"--provider", "codex", "--profile", "default", "--format", "json"}, &jsonV1, &jsonV1Err, "test", now, adapter)
			if code != 0 || !strings.Contains(jsonV1.String(), test.v1Needle) || jsonV1Err.Len() != 0 {
				t.Fatalf("json v1 result: code=%d stdout=%q stderr=%q", code, jsonV1.String(), jsonV1Err.String())
			}

			var jsonV2, jsonV2Err bytes.Buffer
			code = executeWithAdapterAt(t.Context(), []string{"--provider", "codex", "--profile", "default", "--format", "json-v2"}, &jsonV2, &jsonV2Err, "test", now, adapter)
			if code != 0 || !strings.Contains(jsonV2.String(), test.v2Needle) || !strings.Contains(jsonV2.String(), `"credits_has_credits":"false"`) || jsonV2Err.Len() != 0 {
				t.Fatalf("json v2 result: code=%d stdout=%q stderr=%q", code, jsonV2.String(), jsonV2Err.String())
			}
		})
	}
}

func TestCodexControlledSource_controlOnlyCreditsHasNoV1Window(t *testing.T) {
	for _, credits := range []string{`{}`, `{"has_credits":true}`} {
		now := fixedCLINow()
		body := `{"account_id":"acct-test","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":40,"limit_window_seconds":18000},"secondary_window":null},"credits":` + credits + `}`
		adapter, _, _, _ := sourceBindingCodexAdapterWithResponse(t, now, "synthetic-secret", body)

		var scalar, scalarErr bytes.Buffer
		code := executeWithAdapterAt(t.Context(), []string{"value", "--provider", "codex", "--profile", "default", "--window", "credits", "--field", "remaining"}, &scalar, &scalarErr, "test", now, adapter)
		if code != 2 || scalar.Len() != 0 || !strings.Contains(scalarErr.String(), "no matching evidence") {
			t.Fatalf("scalar result for %s: code=%d stdout=%q stderr=%q", credits, code, scalar.String(), scalarErr.String())
		}

		var jsonV1, jsonV1Err bytes.Buffer
		code = executeWithAdapterAt(t.Context(), []string{"--provider", "codex", "--profile", "default", "--format", "json"}, &jsonV1, &jsonV1Err, "test", now, adapter)
		if code != 0 || strings.Contains(jsonV1.String(), `"id":"credits"`) || jsonV1Err.Len() != 0 {
			t.Fatalf("json v1 result for %s: code=%d stdout=%q stderr=%q", credits, code, jsonV1.String(), jsonV1Err.String())
		}

		var jsonV2, jsonV2Err bytes.Buffer
		code = executeWithAdapterAt(t.Context(), []string{"--provider", "codex", "--profile", "default", "--format", "json-v2"}, &jsonV2, &jsonV2Err, "test", now, adapter)
		if code != 0 || jsonV2Err.Len() != 0 {
			t.Fatalf("json v2 result for %s: code=%d stdout=%q stderr=%q", credits, code, jsonV2.String(), jsonV2Err.String())
		}
		if credits == `{"has_credits":true}` && !strings.Contains(jsonV2.String(), `"credits_has_credits":"true"`) {
			t.Fatalf("json v2 lost sourced control: %s", jsonV2.String())
		}
	}
}

func TestCodexControlledSource_aliasControlsStayUnknownOnRefreshAndCacheOnly(t *testing.T) {
	for _, alias := range []string{"rateLimits", "rate_limits"} {
		now := fixedCLINow()
		body := `{"account_id":"acct-test","` + alias + `":{"allowed":false,"limit_reached":true,"primary_window":{"used_percent":40,"limit_window_seconds":18000},"secondary_window":null}}`
		adapter, _, _, _ := sourceBindingCodexAdapterWithResponse(t, now, "synthetic-secret", body)
		for _, extra := range []string{``, `--cache=only`} {
			args := []string{"--provider=codex", "--profile=default", "--format=json-v2"}
			if extra != "" {
				args = append(args, extra)
			}
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
			if code != 0 || stderr.Len() != 0 || !strings.Contains(stdout.String(), `"rate_limit_allowed":"unknown"`) || !strings.Contains(stdout.String(), `"rate_limit_limit_reached":"unknown"`) || strings.Contains(stdout.String(), `"rate_limit.allowed"`) {
				t.Fatalf("alias %s extra %s: code=%d stdout=%q stderr=%q", alias, extra, code, stdout.String(), stderr.String())
			}
		}
	}
}

func TestExecuteJSONV2_cacheOnlyDropsSemanticallyConflictingControlSidecar(t *testing.T) {
	now := fixedCLINow()
	body := `{"account_id":"acct-test","rate_limit":{"allowed":true,"limit_reached":false,"primary_window":{"used_percent":40,"limit_window_seconds":18000},"secondary_window":null},"credits":{"has_credits":true,"unlimited":true}}`
	adapter, _, _, authFile := sourceBindingCodexAdapterWithResponse(t, now, "synthetic-secret", body)
	args := []string{"--provider=codex", "--profile=default", "--format=json-v2"}
	var liveOut, liveErr bytes.Buffer
	if code := executeWithAdapterAt(t.Context(), args, &liveOut, &liveErr, "test", now, adapter); code != 0 || liveErr.Len() != 0 {
		t.Fatalf("live code=%d stdout=%q stderr=%q", code, liveOut.String(), liveErr.String())
	}
	mutateAvailabilityControlSidecar(t, authFile, func(sidecar map[string]any) {
		controls, ok := sidecar["availability_controls"].(map[string]any)
		if !ok {
			t.Fatalf("sidecar controls missing: %v", sidecar)
		}
		controls["rate_limit_allowed"] = "true"
		controls["rate_limit_limit_reached"] = "true"
	})

	var cacheOut, cacheErr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), append(append([]string(nil), args...), "--cache=only"), &cacheOut, &cacheErr, "test", now, adapter)
	if code != 0 || cacheErr.Len() != 0 {
		t.Fatalf("cache code=%d stdout=%q stderr=%q", code, cacheOut.String(), cacheErr.String())
	}
	output := cacheOut.String()
	if !strings.Contains(output, `"rate_limit_allowed":"unknown"`) || !strings.Contains(output, `"rate_limit_limit_reached":"unknown"`) || strings.Contains(output, `"rate_limit.allowed"`) || strings.Contains(output, `"rate_limit.primary_window"`) {
		t.Fatalf("conflicting sidecar was not discarded as a whole: %s", output)
	}
}

func TestCodexControlledSource_reachedTypeConsistencyAcrossRefreshAndCacheOnly(t *testing.T) {
	tests := []struct {
		name        string
		rateFields  string
		credits     string
		wantCode    int
		wantAllowed evidence.ControlState
		wantLimit   evidence.ControlState
		wantType    bool
	}{
		{name: "false limit contradicts reached type", rateFields: `"allowed":false,"limit_reached":false`, credits: `,"credits":{"has_credits":true,"unlimited":true}`, wantCode: 3, wantAllowed: evidence.ControlFalse, wantLimit: evidence.ControlUnknown},
		{name: "allowed true contradicts reached type", rateFields: `"allowed":true`, wantCode: 3, wantAllowed: evidence.ControlUnknown, wantLimit: evidence.ControlUnknown},
		{name: "missing limit permits reached type", rateFields: `"allowed":false`, credits: `,"credits":{"has_credits":true,"unlimited":true}`, wantCode: 0, wantAllowed: evidence.ControlFalse, wantLimit: evidence.ControlUnknown, wantType: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			now := fixedCLINow()
			body := `{"account_id":"acct-test","rate_limit":{` + test.rateFields + `,"primary_window":{"used_percent":40,"limit_window_seconds":18000},"secondary_window":null}` + test.credits + `,"rate_limit_reached_type":{"type":"rate_limit_reached"}}`
			adapter, _, requests, _ := sourceBindingCodexAdapterWithResponse(t, now, "synthetic-secret", body)

			run := func(extra ...string) (int, string, string) {
				args := append([]string{"--provider=codex", "--profile=default", "--format=json-v2"}, extra...)
				var stdout, stderr bytes.Buffer
				code := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
				return code, stdout.String(), stderr.String()
			}
			liveCode, liveOutput, liveStderr := run()
			cacheCode, cacheOutput, cacheStderr := run("--cache=only")
			wantStderr := ""
			if test.wantCode == 3 {
				wantStderr = "remainder: partial evidence\n"
			}
			if liveStderr != wantStderr || cacheStderr != wantStderr {
				t.Fatalf("live stderr=%q cache stderr=%q want %q", liveStderr, cacheStderr, wantStderr)
			}
			if liveCode != test.wantCode || cacheCode != test.wantCode || requests.Load() != 1 {
				t.Fatalf("live=%d cache=%d want=%d requests=%d\nlive: %s\ncache: %s", liveCode, cacheCode, test.wantCode, requests.Load(), liveOutput, cacheOutput)
			}
			liveEnvelope := decodeV2Raw(t, liveOutput)
			cacheEnvelope := decodeV2Raw(t, cacheOutput)
			if liveEnvelope["outcome"] != cacheEnvelope["outcome"] || !reflect.DeepEqual(liveEnvelope["diagnostics"], cacheEnvelope["diagnostics"]) || !reflect.DeepEqual(liveEnvelope["observation_metadata"], cacheEnvelope["observation_metadata"]) {
				t.Fatalf("refresh/cache mismatch\nlive: %s\ncache: %s", liveOutput, cacheOutput)
			}
			metadata := cacheEnvelope["observation_metadata"].([]any)[0].(map[string]any)
			controls := metadata["availability_controls"].(map[string]any)
			_, hasType := controls["rate_limit_reached_type"]
			if controls["rate_limit_allowed"] != string(test.wantAllowed) || controls["rate_limit_limit_reached"] != string(test.wantLimit) || hasType != test.wantType {
				t.Fatalf("cached controls=%v", controls)
			}
			windows := metadata["windows"].(map[string]any)
			primary, ok := windows["five_hour"].(map[string]any)
			if !ok || !reflect.DeepEqual(primary["source_identifiers"], []any{"rate_limit.primary_window"}) {
				t.Fatalf("primary window metadata=%v windows=%v", primary, windows)
			}
			if test.credits != "" && controls["credits_unlimited"] != "true" {
				t.Fatalf("independent unlimited control dropped: %v", controls)
			}
			if test.wantCode == 3 {
				diagnostics := cacheEnvelope["diagnostics"].([]any)
				if len(diagnostics) != 1 || diagnostics[0].(map[string]any)["scope"] != "codex_credit_controls" {
					t.Fatalf("diagnostics=%v", diagnostics)
				}
			}
		})
	}
}

func mutateAvailabilityControlSidecar(t *testing.T, authFile string, mutate func(map[string]any)) {
	t.Helper()
	cacheRoot := filepath.Join(filepath.Dir(authFile), "cache")
	var sidecarPath string
	if err := filepath.WalkDir(cacheRoot, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && entry.Name() == "window-metadata.json" {
			sidecarPath = path
		}
		return err
	}); err != nil || sidecarPath == "" {
		t.Fatalf("find sidecar path=%q err=%v", sidecarPath, err)
	}
	data, err := os.ReadFile(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	var sidecar map[string]any
	if err := json.Unmarshal(data, &sidecar); err != nil {
		t.Fatal(err)
	}
	mutate(sidecar)
	data, err = json.Marshal(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sidecarPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestExecuteJSONV2_cacheOnlyDropsUnlimitedControlSnapshotMismatchAsWhole(t *testing.T) {
	for _, test := range []struct {
		name    string
		credits string
		mutated string
	}{
		{name: "true against finite credits", credits: `{"has_credits":true,"unlimited":false,"balance":"7"}`, mutated: "true"},
		{name: "false against unlimited credits", credits: `{"has_credits":true,"unlimited":true}`, mutated: "false"},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := fixedCLINow()
			body := `{"account_id":"acct-test","rate_limit":{"allowed":false,"limit_reached":false,"primary_window":{"used_percent":40,"limit_window_seconds":18000},"secondary_window":null},"credits":` + test.credits + `}`
			adapter, _, _, authFile := sourceBindingCodexAdapterWithResponse(t, now, "synthetic-secret", body)
			args := []string{"--provider=codex", "--profile=default", "--format=json-v2"}
			var liveOut, liveErr bytes.Buffer
			if code := executeWithAdapterAt(t.Context(), args, &liveOut, &liveErr, "test", now, adapter); code != 0 || liveErr.Len() != 0 {
				t.Fatalf("live code=%d stdout=%q stderr=%q", code, liveOut.String(), liveErr.String())
			}
			mutateAvailabilityControlSidecar(t, authFile, func(sidecar map[string]any) {
				sidecar["availability_controls"].(map[string]any)["credits_unlimited"] = test.mutated
			})

			var cacheOut, cacheErr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), append(append([]string(nil), args...), "--cache=only"), &cacheOut, &cacheErr, "test", now, adapter)
			if code != 0 || cacheErr.Len() != 0 {
				t.Fatalf("cache code=%d stdout=%q stderr=%q", code, cacheOut.String(), cacheErr.String())
			}
			output := cacheOut.String()
			if !strings.Contains(output, `"credits_unlimited":"unknown"`) || !strings.Contains(output, `"rate_limit_allowed":"unknown"`) || strings.Contains(output, `"rate_limit.primary_window"`) || strings.Contains(output, `"source_identifiers":["credits"]`) {
				t.Fatalf("mismatched sidecar was not discarded as a whole: %s", output)
			}
		})
	}
}
