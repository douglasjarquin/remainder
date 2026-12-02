package cache_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func metadataTestObservation(now time.Time) evidence.Observation {
	observation := testObservation(now)
	amount := evidence.JSONNumber("80")
	observation.Windows = []evidence.Window{{ID: "code_review_weekly", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "weekly_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}}}
	observation.Windows[0].Metadata = &evidence.WindowMetadata{
		SourceIdentifiers:  []string{"code_review_rate_limit.secondary_window"},
		ProviderIdentifier: "raw/model identifier",
		Category:           evidence.WindowCategoryRestriction,
		Applicability:      evidence.WindowApplicability{Kind: evidence.ApplicabilityFeature, Subject: "code_review"},
		Pool:               evidence.WindowPool{Status: evidence.PoolStatusUnknown},
	}
	return observation
}

func metadataSidecarPath(store *cache.Store, binding cache.Binding) string {
	return filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "window-metadata.json")
}

func resolveMetadataHit(t *testing.T, store *cache.Store, binding cache.Binding) cache.Result {
	t.Helper()
	result, err := store.Resolve(t.Context(), binding, "", cache.Policy{Mode: cache.ModeOnly, MaxAge: time.Minute}, func(context.Context) cache.FetchResult {
		t.Fatal("cached-only fetch called")
		return cache.FetchResult{}
	})
	if err != nil || !result.FromCache {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	return result
}

func twoWindowMetadataObservation(now time.Time) evidence.Observation {
	observation := metadataTestObservation(now)
	amount := evidence.JSONNumber("90")
	observation.Windows = append(observation.Windows, evidence.Window{ID: "daily", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "daily_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: &evidence.WindowMetadata{SourceIdentifiers: []string{"provider.daily_window"}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}})
	return observation
}

func rewriteWindowMetadataSidecar(t *testing.T, path string, mutate func(map[string]any)) {
	t.Helper()
	data, err := os.ReadFile(path)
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
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStore_WindowMetadataRejectsContradictorySidecarAsWhole(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "missing entry", mutate: func(sidecar map[string]any) {
			sidecar["windows"] = sidecar["windows"].([]any)[:1]
		}},
		{name: "account subject", mutate: func(sidecar map[string]any) {
			sidecar["windows"].([]any)[0].(map[string]any)["applicability"] = map[string]any{"kind": "account", "subject": "raw/model identifier"}
		}},
		{name: "unsupported pool", mutate: func(sidecar map[string]any) {
			sidecar["windows"].([]any)[0].(map[string]any)["pool"] = map[string]any{"status": "established", "id": "arbitrary", "jointly_limits": []any{"daily"}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			binding := testBinding()
			if _, err := store.Put(t.Context(), binding, twoWindowMetadataObservation(now)); err != nil {
				t.Fatal(err)
			}
			rewriteWindowMetadataSidecar(t, metadataSidecarPath(store, binding), test.mutate)
			result := resolveMetadataHit(t, store, binding)
			for index, window := range result.Observation.Windows {
				if window.Metadata != nil {
					t.Fatalf("window %d restored contradictory metadata: %+v", index, window.Metadata)
				}
			}
		})
	}
}

func TestStore_WindowMetadataDropsOnlyOverLimitIdentifiers(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	observation := twoWindowMetadataObservation(now)
	observation.Windows[0].Metadata.ProviderIdentifier = strings.Repeat("x", 513)
	observation.Windows[0].Metadata.ProviderIdentifiers = []evidence.ProviderIdentifier{{Field: "metered_feature", Value: strings.Repeat("x", 513)}, {Field: "limit_name", Value: "short"}}
	if _, err := store.Put(t.Context(), binding, observation); err != nil {
		t.Fatal(err)
	}
	result := resolveMetadataHit(t, store, binding)
	first := result.Observation.Windows[0].Metadata
	second := result.Observation.Windows[1].Metadata
	if first == nil || first.ProviderIdentifier != "" || len(first.ProviderIdentifiers) != 1 || first.ProviderIdentifiers[0].Value != "short" {
		t.Fatalf("first metadata=%+v", first)
	}
	if second == nil || len(second.SourceIdentifiers) != 1 || second.SourceIdentifiers[0] != "provider.daily_window" {
		t.Fatalf("unrelated metadata lost: %+v", second)
	}
}

func TestStore_WindowMetadataRoundTripsOutsideStrictSnapshot(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	original := metadataTestObservation(now)
	if _, err := store.Put(t.Context(), binding, original); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(store.SnapshotPath(binding))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"source_identifiers", "provider_identifier", "raw/model identifier"} {
		if strings.Contains(string(snapshot), forbidden) {
			t.Fatalf("snapshot contains metadata %q: %s", forbidden, snapshot)
		}
	}
	path := metadataSidecarPath(store, binding)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("metadata sidecar mode=%v want 0600", info.Mode().Perm())
	}

	result := resolveMetadataHit(t, store, binding)
	metadata := result.Observation.Windows[0].Metadata
	if metadata == nil || metadata.ProviderIdentifier != "raw/model identifier" || len(metadata.SourceIdentifiers) != 1 || metadata.SourceIdentifiers[0] != "code_review_rate_limit.secondary_window" || metadata.Applicability.Kind != evidence.ApplicabilityFeature {
		t.Fatalf("restored metadata=%+v", metadata)
	}
	original.Account.Binding = evidence.IdentityHistorical
	liveJSON, err := evidence.RenderJSON(original)
	if err != nil {
		t.Fatal(err)
	}
	cachedJSON, err := evidence.RenderJSON(result.Observation)
	if err != nil {
		t.Fatal(err)
	}
	if string(liveJSON) != string(cachedJSON) {
		t.Fatalf("metadata changed strict observation JSON\nlive: %s\ncache: %s", liveJSON, cachedJSON)
	}
}

func TestStore_WindowMetadataMissingCorruptOrMismatchedStaysUnknown(t *testing.T) {
	for name, mutate := range map[string]func(string) error{
		"missing": os.Remove,
		"corrupt": func(path string) error { return os.WriteFile(path, []byte(`{"schema_version":`), 0o600) },
		"mismatched": func(path string) error {
			return os.WriteFile(path, []byte(`{"schema_version":"v1","binding":"wrong","generation":"wrong","provider":"codex","observed_at":"2026-09-09T12:00:00Z","window_count":1,"windows":[]}`), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			binding := testBinding()
			if _, err := store.Put(t.Context(), binding, metadataTestObservation(now)); err != nil {
				t.Fatal(err)
			}
			if err := mutate(metadataSidecarPath(store, binding)); err != nil {
				t.Fatal(err)
			}

			result := resolveMetadataHit(t, store, binding)
			if result.Observation.Windows[0].Metadata != nil {
				t.Fatalf("metadata=%+v", result.Observation.Windows[0].Metadata)
			}
		})
	}
}

func TestStore_ObservationWithoutMetadataRemovesStaleWindowMetadataSidecar(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	if _, err := store.Put(t.Context(), binding, metadataTestObservation(now)); err != nil {
		t.Fatal(err)
	}
	plain := testObservation(now)
	amount := evidence.JSONNumber("80")
	plain.Windows = []evidence.Window{{ID: "weekly", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "weekly_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}}}
	if _, err := store.Put(t.Context(), binding, plain); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(metadataSidecarPath(store, binding)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale metadata sidecar remained: %v", err)
	}
	result := resolveMetadataHit(t, store, binding)
	if result.Observation.Windows[0].Metadata != nil {
		t.Fatalf("metadata=%+v", result.Observation.Windows[0].Metadata)
	}
}

func providerMetadataBinding(provider evidence.Provider) cache.Binding {
	return cache.Binding{Provider: provider, Profile: "default", ResponseBoundary: "usage", SourceKind: "native_file_http", SourceName: string(provider) + "_auth", CredentialFingerprint: "fingerprint"}
}

func providerMetadataObservation(provider evidence.Provider, now time.Time, windows ...evidence.Window) evidence.Observation {
	observation := testObservation(now)
	observation.Provider = provider
	observation.Source = evidence.SourceIdentity{Kind: "native_file_http", Name: string(provider) + "_auth"}
	observation.Windows = windows
	return observation
}

func metadataTestWindow(id evidence.WindowID, metadata *evidence.WindowMetadata) evidence.Window {
	amount := evidence.JSONNumber("80")
	return evidence.Window{ID: id, Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: string(id) + "_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: metadata}
}

func unknownMetadata(sources ...string) *evidence.WindowMetadata {
	return &evidence.WindowMetadata{SourceIdentifiers: sources, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}
}

func TestStore_WindowMetadataAcceptsPinnedProviderApplicabilityRules(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		provider evidence.Provider
		window   evidence.Window
	}{
		{"grok", metadataTestWindow("product:api", &evidence.WindowMetadata{SourceIdentifiers: []string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, ProviderIdentifier: "1", Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityProduct, Subject: "1"}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}})},
		{"devin", metadataTestWindow("daily", &evidence.WindowMetadata{SourceIdentifiers: []string{"userStatus.planStatus.dailyQuotaRemainingPercent", "userStatus.planStatus.dailyQuotaResetAtUnix"}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityAccount}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}})},
	} {
		t.Run(string(test.provider), func(t *testing.T) {
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			binding := providerMetadataBinding(test.provider)
			if _, err := store.Put(t.Context(), binding, providerMetadataObservation(test.provider, now, test.window)); err != nil {
				t.Fatal(err)
			}
			result := resolveMetadataHit(t, store, binding)
			if result.Observation.Windows[0].Metadata == nil || result.Observation.Windows[0].Metadata.Applicability != test.window.Metadata.Applicability {
				t.Fatalf("metadata=%+v", result.Observation.Windows[0].Metadata)
			}
		})
	}
}

func TestStore_WindowMetadataRejectsProviderApplicabilityContradictionsAsWhole(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name     string
		provider evidence.Provider
		valid    evidence.Window
		forged   evidence.Window
		kind     evidence.ApplicabilityKind
		subject  string
	}{
		{"codex additional feature", "codex", metadataTestWindow("weekly", unknownMetadata("rate_limit.secondary_window")), metadataTestWindow("model_x_window_3600", unknownMetadata("additional_rate_limits[0].rate_limit.primary_window")), evidence.ApplicabilityFeature, "code_review"},
		{"codex base feature", "codex", metadataTestWindow("credits", &evidence.WindowMetadata{SourceIdentifiers: []string{"credits"}, Category: evidence.WindowCategoryBalance, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}), metadataTestWindow("weekly", unknownMetadata("rate_limit.secondary_window")), evidence.ApplicabilityFeature, "code_review"},
		{"grok prepaid product", "grok", metadataTestWindow("credits", unknownMetadata("GetGrokCreditsConfigResponse.credits_config.field_1")), metadataTestWindow("prepaid", &evidence.WindowMetadata{SourceIdentifiers: []string{"GetGrokCreditsConfigResponse.credits_config.field_12"}, Category: evidence.WindowCategoryBalance, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}), evidence.ApplicabilityProduct, "1"},
		{"grok shared product", "grok", metadataTestWindow("prepaid", &evidence.WindowMetadata{SourceIdentifiers: []string{"GetGrokCreditsConfigResponse.credits_config.field_12"}, Category: evidence.WindowCategoryBalance, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}), metadataTestWindow("credits", unknownMetadata("GetGrokCreditsConfigResponse.credits_config.field_1")), evidence.ApplicabilityProduct, "1"},
		{"devin acu account", "devin", metadataTestWindow("daily", &evidence.WindowMetadata{SourceIdentifiers: []string{"userStatus.planStatus.dailyQuotaRemainingPercent"}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityAccount}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}), metadataTestWindow("acu", &evidence.WindowMetadata{SourceIdentifiers: []string{"userStatus.planStatus.acuConsumed"}, Category: evidence.WindowCategoryAllowance, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}), evidence.ApplicabilityAccount, ""},
		{"devin credit account", "devin", metadataTestWindow("daily", &evidence.WindowMetadata{SourceIdentifiers: []string{"userStatus.planStatus.dailyQuotaRemainingPercent"}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityAccount}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}), metadataTestWindow("prompt_credits", &evidence.WindowMetadata{SourceIdentifiers: []string{"userStatus.planStatus.usedPromptCredits"}, Category: evidence.WindowCategoryBalance, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}), evidence.ApplicabilityAccount, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			binding := providerMetadataBinding(test.provider)
			if _, err := store.Put(t.Context(), binding, providerMetadataObservation(test.provider, now, test.valid, test.forged)); err != nil {
				t.Fatal(err)
			}
			rewriteWindowMetadataSidecar(t, metadataSidecarPath(store, binding), func(sidecar map[string]any) {
				applicability := map[string]any{"kind": string(test.kind)}
				if test.subject != "" {
					applicability["subject"] = test.subject
				}
				sidecar["windows"].([]any)[1].(map[string]any)["applicability"] = applicability
			})
			result := resolveMetadataHit(t, store, binding)
			for index, window := range result.Observation.Windows {
				if window.Metadata != nil {
					t.Fatalf("window %d restored metadata from contradictory sidecar: %+v", index, window.Metadata)
				}
			}
		})
	}
}

func metadataControlObservation(now time.Time) evidence.Observation {
	observation := metadataTestObservation(now)
	observation.Controls = &evidence.AvailabilityControls{CreditsHasCredits: evidence.ControlTrue, CreditsUnlimited: evidence.ControlFalse, SpendControlReached: evidence.ControlTrue, RateLimitAllowed: evidence.ControlFalse, RateLimitLimitReached: evidence.ControlTrue, RateLimitReachedType: "workspace_owner_credits_depleted", RateLimitReachedTypeSet: true, ExtraUsageEnabled: evidence.ControlUnknown, SpendCapStatus: evidence.ControlUnknown}
	return observation
}

func TestStore_AvailabilityControlsRoundTripWithOriginalObservationTime(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	observedAt := now.Add(-20 * time.Second)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	if _, err := store.Put(t.Context(), binding, metadataControlObservation(observedAt)); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(store.SnapshotPath(binding))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(snapshot), "availability_controls") || strings.Contains(string(snapshot), "workspace_owner_credits_depleted") {
		t.Fatalf("strict snapshot contains control metadata: %s", snapshot)
	}
	result := resolveMetadataHit(t, store, binding)
	if !result.Observation.ObservedAt.Equal(observedAt) {
		t.Fatalf("observed_at=%s want original %s", result.Observation.ObservedAt, observedAt)
	}
	controls := result.Observation.Controls
	if controls == nil || controls.CreditsHasCredits != evidence.ControlTrue || controls.CreditsUnlimited != evidence.ControlFalse || controls.SpendControlReached != evidence.ControlTrue || controls.RateLimitAllowed != evidence.ControlFalse || controls.RateLimitLimitReached != evidence.ControlTrue || !controls.RateLimitReachedTypeSet || controls.RateLimitReachedType != "workspace_owner_credits_depleted" {
		t.Fatalf("restored controls=%+v", controls)
	}
}

func TestStore_AvailabilityControlsRejectForgedSidecarAsWhole(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "invalid state", mutate: func(sidecar map[string]any) {
			sidecar["availability_controls"].(map[string]any)["spend_control_reached"] = "enabled"
		}},
		{name: "unrecognized reached type", mutate: func(sidecar map[string]any) {
			sidecar["availability_controls"].(map[string]any)["rate_limit_reached_type"] = "spending_allowed"
		}},
		{name: "wrong type", mutate: func(sidecar map[string]any) {
			sidecar["availability_controls"].(map[string]any)["credits_has_credits"] = true
		}},
		{name: "fabricated extra usage", mutate: func(sidecar map[string]any) {
			sidecar["availability_controls"].(map[string]any)["extra_usage_enabled"] = "true"
		}},
		{name: "fabricated spend cap", mutate: func(sidecar map[string]any) {
			sidecar["availability_controls"].(map[string]any)["spend_cap_status"] = "false"
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			binding := testBinding()
			if _, err := store.Put(t.Context(), binding, metadataControlObservation(now)); err != nil {
				t.Fatal(err)
			}
			rewriteWindowMetadataSidecar(t, metadataSidecarPath(store, binding), test.mutate)
			result := resolveMetadataHit(t, store, binding)
			if result.Observation.Controls != nil {
				t.Fatalf("forged controls restored: %+v", result.Observation.Controls)
			}
			for index, window := range result.Observation.Windows {
				if window.Metadata != nil {
					t.Fatalf("window %d restored metadata from forged sidecar: %+v", index, window.Metadata)
				}
			}
		})
	}
}

func TestStore_AvailabilityControlsRejectSemanticAndSnapshotConflictsAsWhole(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "allowed and limit reached", mutate: func(sidecar map[string]any) {
			controls := sidecar["availability_controls"].(map[string]any)
			controls["rate_limit_allowed"] = "true"
			controls["rate_limit_limit_reached"] = "true"
		}},
		{name: "unlimited without bound credits window", mutate: func(sidecar map[string]any) {
			sidecar["availability_controls"].(map[string]any)["credits_unlimited"] = "true"
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			binding := testBinding()
			if _, err := store.Put(t.Context(), binding, metadataControlObservation(now)); err != nil {
				t.Fatal(err)
			}
			rewriteWindowMetadataSidecar(t, metadataSidecarPath(store, binding), test.mutate)
			result := resolveMetadataHit(t, store, binding)
			if result.Observation.Controls != nil {
				t.Fatalf("conflicting controls restored: %+v", result.Observation.Controls)
			}
			for index, window := range result.Observation.Windows {
				if window.Metadata != nil {
					t.Fatalf("window %d restored metadata from conflicting sidecar: %+v", index, window.Metadata)
				}
			}
		})
	}
}

func TestStore_AvailabilityControlsRejectUnlimitedSnapshotFalseMismatchAsWhole(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	observation := metadataControlObservation(now)
	observation.Controls.CreditsUnlimited = evidence.ControlFalse
	observation.Windows = append(observation.Windows, evidence.Window{ID: "credits", Scope: evidence.ScopeAccount, Unit: "credits", Limits: []evidence.Limit{{ID: "credits_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueUnlimited}}}, Metadata: &evidence.WindowMetadata{SourceIdentifiers: []string{"credits"}, Category: evidence.WindowCategoryBalance, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}})
	if _, err := store.Put(t.Context(), binding, observation); err != nil {
		t.Fatal(err)
	}
	result := resolveMetadataHit(t, store, binding)
	if result.Observation.Controls != nil {
		t.Fatalf("false unlimited control restored against unlimited snapshot: %+v", result.Observation.Controls)
	}
	for index, window := range result.Observation.Windows {
		if window.Metadata != nil {
			t.Fatalf("window %d restored metadata from mismatched sidecar: %+v", index, window.Metadata)
		}
	}
}

func TestStore_AvailabilityControlsReachedTypeConsistency(t *testing.T) {
	for _, test := range []struct {
		name        string
		allowed     evidence.ControlState
		limit       evidence.ControlState
		wantRestore bool
	}{
		{name: "reached type with false limit is rejected", allowed: evidence.ControlFalse, limit: evidence.ControlFalse},
		{name: "reached type with allowed true is rejected", allowed: evidence.ControlTrue, limit: evidence.ControlUnknown},
		{name: "reached type with unknown limit is restored", allowed: evidence.ControlFalse, limit: evidence.ControlUnknown, wantRestore: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			binding := testBinding()
			if _, err := store.Put(t.Context(), binding, metadataControlObservation(now)); err != nil {
				t.Fatal(err)
			}
			rewriteWindowMetadataSidecar(t, metadataSidecarPath(store, binding), func(sidecar map[string]any) {
				controls := sidecar["availability_controls"].(map[string]any)
				controls["rate_limit_allowed"] = string(test.allowed)
				controls["rate_limit_limit_reached"] = string(test.limit)
			})
			result := resolveMetadataHit(t, store, binding)
			if !test.wantRestore {
				if result.Observation.Controls != nil {
					t.Fatalf("contradictory controls restored: %+v", result.Observation.Controls)
				}
				for index, window := range result.Observation.Windows {
					if window.Metadata != nil {
						t.Fatalf("window %d restored metadata from contradictory sidecar: %+v", index, window.Metadata)
					}
				}
				return
			}
			controls := result.Observation.Controls
			if controls == nil || !controls.RateLimitReachedTypeSet || controls.RateLimitReachedType != "workspace_owner_credits_depleted" || controls.RateLimitLimitReached != evidence.ControlUnknown {
				t.Fatalf("consistent controls not restored: %+v", controls)
			}
			if result.Observation.Windows[0].Metadata == nil || len(result.Observation.Windows[0].Metadata.SourceIdentifiers) != 1 {
				t.Fatalf("independent window metadata dropped: %+v", result.Observation.Windows[0].Metadata)
			}
		})
	}
}

func TestStore_OldObservationHasNoPersistedControls(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	if _, err := store.Put(t.Context(), binding, metadataTestObservation(now)); err != nil {
		t.Fatal(err)
	}
	result := resolveMetadataHit(t, store, binding)
	if result.Observation.Controls != nil {
		t.Fatalf("old observation synthesized controls: %+v", result.Observation.Controls)
	}
}
