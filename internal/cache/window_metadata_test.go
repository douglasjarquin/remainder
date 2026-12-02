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
	observation.Windows = []evidence.Window{{ID: "weekly", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "weekly_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}}}
	observation.Windows[0].Metadata = &evidence.WindowMetadata{
		SourceIdentifiers:  []string{"provider.raw_window"},
		ProviderIdentifier: "raw/model identifier",
		Category:           evidence.WindowCategoryRestriction,
		Applicability:      evidence.WindowApplicability{Kind: evidence.ApplicabilityFeature, Subject: "raw/model identifier"},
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
	if metadata == nil || metadata.ProviderIdentifier != "raw/model identifier" || len(metadata.SourceIdentifiers) != 1 || metadata.SourceIdentifiers[0] != "provider.raw_window" || metadata.Applicability.Kind != evidence.ApplicabilityFeature {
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
