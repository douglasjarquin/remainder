package cache_test

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func sidecarTestObservation(now time.Time) evidence.Observation {
	observation := testObservation(now)
	observation.Outcome = evidence.OutcomePartial
	observation.Failures = []evidence.Failure{{
		Scope:   "plan",
		Message: "supplemental plan unavailable",
		Cause: &cache.FetchError{
			Kind:    cache.FailureTransient,
			Detail:  cache.FailureDetailRateLimited,
			RetryAt: now.Add(30 * time.Second),
			Err:     errors.New("raw provider failure with synthetic-secret"),
		},
	}}
	return observation
}

func sidecarPath(store *cache.Store, binding cache.Binding) string {
	return filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "supplemental-failures.json")
}

func resolveSidecarHit(t *testing.T, store *cache.Store, binding cache.Binding) cache.Result {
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

func TestStore_SupplementalSidecarRoundTripsSanitizedFailure(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	if _, err := store.Put(t.Context(), binding, sidecarTestObservation(now)); err != nil {
		t.Fatal(err)
	}
	snapshot, err := os.ReadFile(store.SnapshotPath(binding))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(snapshot), "supplemental_failures") {
		t.Fatalf("snapshot contains supplemental metadata: %s", snapshot)
	}
	path := sidecarPath(store, binding)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("sidecar mode=%v want 0600", info.Mode().Perm())
	}
	for _, forbidden := range []string{"synthetic-secret", "raw provider failure"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("sidecar contains forbidden value %q: %s", forbidden, data)
		}
	}

	result := resolveSidecarHit(t, store, binding)
	if len(result.Observation.Failures) != 1 {
		t.Fatalf("failures=%+v", result.Observation.Failures)
	}
	failure, ok := errors.AsType[*cache.FetchError](result.Observation.Failures[0].Cause)
	if !ok || failure.Kind != cache.FailureTransient || failure.Detail != cache.FailureDetailRateLimited || !failure.RetryAt.Equal(now.Add(30*time.Second)) {
		t.Fatalf("restored cause=%+v", result.Observation.Failures[0].Cause)
	}
}

func TestStore_SupplementalSidecarMissingCorruptOrMismatchedIsIgnored(t *testing.T) {
	for name, mutate := range map[string]func(string) error{
		"missing": os.Remove,
		"corrupt": func(path string) error { return os.WriteFile(path, []byte(`{"schema_version":`), 0o600) },
		"mismatched": func(path string) error {
			return os.WriteFile(path, []byte(`{"schema_version":"v1","binding":"wrong","generation":"wrong","provider":"codex","observed_at":"2026-09-09T12:00:00Z","failure_count":1,"failures":[]}`), 0o600)
		},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
			store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
			binding := testBinding()
			if _, err := store.Put(t.Context(), binding, sidecarTestObservation(now)); err != nil {
				t.Fatal(err)
			}
			if err := mutate(sidecarPath(store, binding)); err != nil {
				t.Fatal(err)
			}

			result := resolveSidecarHit(t, store, binding)

			if len(result.Observation.Failures) != 1 || result.Observation.Failures[0].Cause != nil {
				t.Fatalf("failures=%+v", result.Observation.Failures)
			}
		})
	}
}

func TestStore_CompleteObservationRemovesStaleSupplementalSidecar(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	if _, err := store.Put(t.Context(), binding, sidecarTestObservation(now)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sidecarPath(store, binding)); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Put(t.Context(), binding, testObservation(now)); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(sidecarPath(store, binding)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale sidecar remained: %v", err)
	}
	resolveSidecarHit(t, store, binding)
}

func TestStore_SupplementalSidecarWriteFailureDoesNotBreakSnapshot(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	if err := os.MkdirAll(filepath.Dir(store.SnapshotPath(binding)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sidecarPath(store, binding), 0o700); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Put(t.Context(), binding, sidecarTestObservation(now)); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(store.SnapshotPath(binding)); err != nil {
		t.Fatal(err)
	}
	result := resolveSidecarHit(t, store, binding)
	if len(result.Observation.Failures) != 1 || result.Observation.Failures[0].Cause != nil {
		t.Fatalf("failures=%+v", result.Observation.Failures)
	}
}

func duplicateSupplementalFailureIndex(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sidecar map[string]any
	if err := json.Unmarshal(data, &sidecar); err != nil {
		t.Fatal(err)
	}
	failures, ok := sidecar["failures"].([]any)
	if !ok || len(failures) != 1 {
		t.Fatalf("sidecar failures=%v", sidecar["failures"])
	}
	first, ok := failures[0].(map[string]any)
	if !ok || first["index"] != float64(0) || first["scope"] != "plan" {
		t.Fatalf("sidecar failure=%v", failures[0])
	}
	failures = append(failures, map[string]any{"index": 0, "scope": "plan", "kind": "revoked"})
	sidecar["failures"] = failures
	data, err = json.Marshal(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStore_SupplementalSidecarDuplicateFailureIndexIsIgnored(t *testing.T) {
	now := time.Date(2026, time.September, 9, 12, 0, 0, 0, time.UTC)
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := testBinding()
	if _, err := store.Put(t.Context(), binding, sidecarTestObservation(now)); err != nil {
		t.Fatal(err)
	}
	duplicateSupplementalFailureIndex(t, sidecarPath(store, binding))

	for _, mode := range []cache.Mode{cache.ModeOnly, cache.ModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			fetchCalls := 0
			result, err := store.Resolve(t.Context(), binding, "", cache.Policy{Mode: mode, MaxAge: time.Minute}, func(context.Context) cache.FetchResult {
				fetchCalls++
				return cache.FetchResult{Observation: sidecarTestObservation(now)}
			})
			if err != nil || !result.FromCache || fetchCalls != 0 {
				t.Fatalf("result=%+v error=%v fetchCalls=%d", result, err, fetchCalls)
			}
			if result.Observation.Outcome != evidence.OutcomePartial || len(result.Observation.Failures) != 1 || result.Observation.Failures[0].Cause != nil {
				t.Fatalf("observation=%+v failures=%+v", result.Observation, result.Observation.Failures)
			}
		})
	}
}
