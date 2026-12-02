package cli

import (
	"bytes"
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func duplicateRound8SupplementalFailureIndex(t *testing.T, path string) {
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

func TestExecuteJSONV2_freshnessRejectionIsInvalidSelection(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	observation.Freshness = evidence.FreshStale
	adapter := &fixtureAdapter{observation: observation}
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--freshness=fresh", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	envelope := decodeV2Envelope(t, stdout.String())
	if code != 2 || envelope.Outcome != string(evidence.OutcomeUnavailable) || len(envelope.Observations) != 0 || len(envelope.Diagnostics) != 1 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	diagnostic := envelope.Diagnostics[0]
	if diagnostic.Category != diagnosticInvalidSelection || diagnostic.Origin != "cli" || diagnostic.Scope != "freshness" {
		t.Fatalf("diagnostic=%+v stdout=%q", diagnostic, stdout.String())
	}
}

func TestExecuteJSONV2_duplicateSupplementalFailureIndexDropsSidecarTyping(t *testing.T) {
	now := fixedCLINow()
	clock := func() time.Time { return now }
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: clock})
	adapter, requests := round5CursorRateLimitedPlanAdapter(t, now, store)
	args := []string{"--provider=cursor", "--profile=default", "--allow-keychain-prompt", "--format=json-v2"}
	var seedOut, seedErr bytes.Buffer
	seed := executeWithAdapterAt(t.Context(), args, &seedOut, &seedErr, "test", now, adapter)
	if seed != 3 || requests.Load() != 3 {
		t.Fatalf("seed code=%d requests=%d stdout=%q stderr=%q", seed, requests.Load(), seedOut.String(), seedErr.String())
	}
	binding, err := adapter.cursor.CacheBinding(t.Context(), evidence.Request{Provider: "cursor", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	duplicateRound8SupplementalFailureIndex(t, filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "supplemental-failures.json"))

	for _, test := range []struct {
		name  string
		extra []string
	}{
		{name: "cache-only", extra: []string{"--cache=only"}},
		{name: "automatic"},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := requests.Load()
			runArgs := append(append([]string{}, args...), test.extra...)
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), runArgs, &stdout, &stderr, "test", now, adapter)
			if code != 3 || requests.Load() != before {
				t.Fatalf("code=%d requests=%d before=%d stdout=%q stderr=%q", code, requests.Load(), before, stdout.String(), stderr.String())
			}
			envelope := decodeV2Raw(t, stdout.String())
			observations, _ := envelope["observations"].([]any)
			diagnostics, _ := envelope["diagnostics"].([]any)
			if envelope["outcome"] != string(evidence.OutcomePartial) || len(observations) != 1 {
				t.Fatalf("outcome=%v observations=%v stdout=%q", envelope["outcome"], observations, stdout.String())
			}
			observation, _ := observations[0].(map[string]any)
			if observation["outcome"] != string(evidence.OutcomePartial) {
				t.Fatalf("observation=%v stdout=%q", observation, stdout.String())
			}
			planFound := false
			for _, value := range diagnostics {
				diagnostic, _ := value.(map[string]any)
				if _, typed := diagnostic["failure_kind"]; typed {
					t.Fatalf("diagnostic carries failure_kind: %v stdout=%q", diagnostic, stdout.String())
				}
				if _, typed := diagnostic["provider_retry_at"]; typed {
					t.Fatalf("diagnostic carries provider_retry_at: %v stdout=%q", diagnostic, stdout.String())
				}
				if diagnostic["category"] == diagnosticQuotaCollectionFailure && diagnostic["scope"] == "plan" {
					planFound = true
				}
			}
			if !planFound {
				t.Fatalf("plan diagnostic missing: %v stdout=%q", diagnostics, stdout.String())
			}
		})
	}
	if requests.Load() != 3 {
		t.Fatalf("requests=%d", requests.Load())
	}
}
