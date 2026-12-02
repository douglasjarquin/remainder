package cli

import (
	"bytes"
	json "encoding/json/v2"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func round9Sidecar(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sidecar map[string]any
	if err := json.Unmarshal(data, &sidecar); err != nil {
		t.Fatal(err)
	}
	return sidecar
}

func writeRound9Sidecar(t *testing.T, path string, sidecar map[string]any) {
	t.Helper()
	data, err := json.Marshal(sidecar)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func seedRound9Cursor(t *testing.T, now time.Time, store *cache.Store, planStatus, sandStatus int) (runtimeAdapter, *atomic.Int32, string) {
	t.Helper()
	adapter, requests := round5CursorSupplementalStatusAdapter(t, now, store, planStatus, sandStatus)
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
	return adapter, requests, filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "supplemental-failures.json")
}

func assertRound9CachedPartialDropsTyping(t *testing.T, adapter runtimeAdapter, requests *atomic.Int32, now time.Time, wantFailures int) {
	t.Helper()
	args := []string{"--provider=cursor", "--profile=default", "--allow-keychain-prompt", "--format=json-v2"}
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
			failures, _ := observation["failures"].([]any)
			if observation["outcome"] != string(evidence.OutcomePartial) || len(failures) != wantFailures {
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
}

func TestExecuteJSONV2_rateLimitedDetailOnPermanentSidecarFailureDropsTyping(t *testing.T) {
	now := fixedCLINow()
	clock := func() time.Time { return now }
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: clock})
	adapter, requests, path := seedRound9Cursor(t, now, store, http.StatusForbidden, 0)
	sidecar := round9Sidecar(t, path)
	failures, ok := sidecar["failures"].([]any)
	if !ok || len(failures) != 1 {
		t.Fatalf("sidecar failures=%v", sidecar["failures"])
	}
	entry, ok := failures[0].(map[string]any)
	if !ok || entry["kind"] != string(cache.FailurePermanent) {
		t.Fatalf("sidecar failure=%v", failures[0])
	}
	entry["detail"] = cache.FailureDetailRateLimited
	writeRound9Sidecar(t, path, sidecar)

	assertRound9CachedPartialDropsTyping(t, adapter, requests, now, 1)
	if requests.Load() != 3 {
		t.Fatalf("requests=%d", requests.Load())
	}
}

func TestExecuteJSONV2_equalCountDuplicateSupplementalFailureIndexesDropTyping(t *testing.T) {
	now := fixedCLINow()
	clock := func() time.Time { return now }
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: clock})
	adapter, requests, path := seedRound9Cursor(t, now, store, http.StatusTooManyRequests, http.StatusTooManyRequests)
	sidecar := round9Sidecar(t, path)
	failures, ok := sidecar["failures"].([]any)
	if !ok || len(failures) != 2 {
		t.Fatalf("sidecar failures=%v", sidecar["failures"])
	}
	first, ok := failures[0].(map[string]any)
	if !ok || first["index"] != float64(0) || first["scope"] != "plan" {
		t.Fatalf("sidecar failure=%v", failures[0])
	}
	sidecar["failures"] = []any{first, map[string]any{"index": 0, "scope": "plan", "kind": "revoked"}}
	writeRound9Sidecar(t, path, sidecar)

	assertRound9CachedPartialDropsTyping(t, adapter, requests, now, 2)
	if requests.Load() != 3 {
		t.Fatalf("requests=%d", requests.Load())
	}
}

func TestResultDiagnostics_rateLimitedDetailRequiresTransientKind(t *testing.T) {
	for _, test := range []struct {
		name string
		kind cache.FailureKind
		want string
	}{
		{name: "transient", kind: cache.FailureTransient, want: cache.FailureDetailRateLimited},
		{name: "permanent", kind: cache.FailurePermanent, want: string(cache.FailurePermanent)},
		{name: "revoked", kind: cache.FailureRevoked, want: string(cache.FailureRevoked)},
		{name: "account mismatch", kind: cache.FailureAccountMismatch, want: string(cache.FailureAccountMismatch)},
	} {
		t.Run(test.name, func(t *testing.T) {
			observation := providerObservation(fixedCLINow(), "codex")
			observation.Failures = []evidence.Failure{{Scope: "plan", Message: "synthetic failure", Cause: &cache.FetchError{Kind: test.kind, Detail: cache.FailureDetailRateLimited}}}
			diagnostics := observationFailureDiagnostics(observation)
			if len(diagnostics) != 1 || diagnostics[0].FailureKind != test.want {
				t.Fatalf("diagnostics=%+v", diagnostics)
			}
			err := &cache.FetchError{Kind: test.kind, Detail: cache.FailureDetailRateLimited, Err: errors.New("synthetic failure")}
			diagnostic := diagnosticForError(evidence.Request{Provider: "codex", Profile: "default"}, err, cache.Result{FailureKind: test.kind})
			if diagnostic.FailureKind != test.want {
				t.Fatalf("diagnostic=%+v", diagnostic)
			}
		})
	}
}
