package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/codex"
	"github.com/douglasjarquin/remainder/internal/cursor"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func round5CursorRateLimitedPlanAdapter(t *testing.T, now time.Time, store *cache.Store) (runtimeAdapter, *atomic.Int32) {
	t.Helper()
	return round5CursorSupplementalStatusAdapter(t, now, store, http.StatusTooManyRequests, 0)
}

func round5CursorSupplementalStatusAdapter(t *testing.T, now time.Time, store *cache.Store, planStatus, sandStatus int) (runtimeAdapter, *atomic.Int32) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Cursor source is unsupported")
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch filepath.Base(r.URL.Path) {
		case "GetCurrentPeriodUsage":
			_, _ = w.Write([]byte(`{"billingCycleStart":"2026-08-15T00:00:00Z","billingCycleEnd":"2026-09-15T00:00:00Z","planUsage":{"totalPercentUsed":25,"autoPercentUsed":50,"apiPercentUsed":0},"spendLimitUsage":{"individualLimit":2000,"individualRemaining":1250,"individualUsed":750}}`))
		case "GetPlanInfo":
			writeRound5Status(w, planStatus)
		case "GetSandUsageStatus":
			writeRound5Status(w, sandStatus)
		default:
			t.Fatalf("unexpected Cursor RPC %q", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	directory := t.TempDir()
	options := cursor.Options{Endpoint: server.URL, Client: server.Client(), Timeout: time.Second, Now: func() time.Time { return now }}
	if runtime.GOOS == "darwin" {
		configFile := filepath.Join(directory, "cli-config.json")
		if err := os.WriteFile(configFile, []byte(`{"authInfo":{"userId":"user-1"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		options.ConfigFile = configFile
		options.KeychainReader = func(context.Context) (string, error) { return "synthetic-cursor-token", nil }
	} else {
		authFile := filepath.Join(directory, "auth.json")
		if err := os.WriteFile(authFile, []byte(`{"accessToken":"synthetic-cursor-token"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		options.AuthFile = authFile
	}
	adapter := runtimeAdapter{cursor: cursor.New(options)}
	if store != nil {
		adapter.newStore = func() (*cache.Store, error) { return store, nil }
	}
	return adapter, &requests
}

func writeRound5Status(w http.ResponseWriter, status int) {
	if status == 0 {
		_, _ = w.Write([]byte(`{}`))
		return
	}
	if status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "30")
	}
	w.WriteHeader(status)
}

func round5CodexLockAdapter(t *testing.T, now time.Time, operationTimeout time.Duration) (runtimeAdapter, *cache.Store, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":1}}}`))
	}))
	t.Cleanup(server.Close)
	directory := t.TempDir()
	authFile := filepath.Join(directory, "auth.json")
	if err := os.WriteFile(authFile, []byte(`{"tokens":{"access_token":"synthetic-secret","account_id":"acct-test"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return now }
	store := cache.New(filepath.Join(directory, "cache"), cache.Options{Now: clock, OperationTimeout: operationTimeout})
	adapter := runtimeAdapter{
		codex:    codex.New(codex.Options{AuthFile: authFile, Endpoints: []string{server.URL}, Client: server.Client(), Timeout: time.Second, Now: clock}),
		newStore: func() (*cache.Store, error) { return store, nil },
	}
	return adapter, store, &requests
}

func holdRound5CodexRefreshLock(t *testing.T, adapter runtimeAdapter, store *cache.Store) {
	t.Helper()
	binding, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Dir(store.SnapshotPath(binding))
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(directory, "refresh.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		_ = lock.Close()
	})
}

func assertRound5CacheRefreshDiagnostic(t *testing.T, output string, provider evidence.Provider) {
	t.Helper()
	envelope := decodeV2Raw(t, output)
	diagnostics, _ := envelope["diagnostics"].([]any)
	matches := 0
	for _, value := range diagnostics {
		diagnostic, _ := value.(map[string]any)
		if diagnostic["provider"] == string(provider) && diagnostic["category"] == diagnosticQuotaCollectionFailure {
			matches++
			if diagnostic["origin"] != "cache" || diagnostic["scope"] != "refresh" {
				t.Fatalf("diagnostic=%v stdout=%q", diagnostic, output)
			}
		}
	}
	if matches != 1 {
		t.Fatalf("cache refresh diagnostics=%d stdout=%q", matches, output)
	}
}

func TestExecuteJSONV2_lockWaitStoreDeadlineReportsCacheRefresh(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests := round5CodexLockAdapter(t, now, 100*time.Millisecond)
	holdRound5CodexRefreshLock(t, adapter, store)
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 1 || requests.Load() != 0 {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
	assertRound5CacheRefreshDiagnostic(t, stdout.String(), "codex")
}

func TestExecuteJSONV2_lockWaitCallerDeadlineReportsCacheRefresh(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests := round5CodexLockAdapter(t, now, 0)
	holdRound5CodexRefreshLock(t, adapter, store)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(ctx, []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 1 || requests.Load() != 0 {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
	assertRound5CacheRefreshDiagnostic(t, stdout.String(), "codex")
}

func TestExecuteJSONV2_mixedLockWaitStoreDeadlineReportsCacheRefresh(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests := round5CodexLockAdapter(t, now, 0)
	adapter.allTimeout = 100 * time.Millisecond
	holdRound5CodexRefreshLock(t, adapter, store)
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--all", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 1 || requests.Load() != 0 {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
	assertRound5CacheRefreshDiagnostic(t, stdout.String(), "codex")
}

func assertRound5TypedPlanDiagnostic(t *testing.T, output string, now time.Time) {
	t.Helper()
	envelope := decodeV2Envelope(t, output)
	wantRetryAt := now.Add(30 * time.Second).Format(time.RFC3339Nano)
	found := false
	for _, diagnostic := range envelope.Diagnostics {
		if diagnostic.Scope == "plan" && diagnostic.FailureKind == cache.FailureDetailRateLimited && diagnostic.ProviderRetryAt == wantRetryAt {
			found = true
		}
	}
	if !found {
		t.Fatalf("diagnostics=%+v stdout=%q", envelope.Diagnostics, output)
	}
}

func TestExecuteJSONV2_cursorImmediateCacheHitPreservesSupplementalFailureMetadata(t *testing.T) {
	now := fixedCLINow()
	clock := func() time.Time { return now }
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: clock})
	adapter, requests := round5CursorRateLimitedPlanAdapter(t, now, store)
	args := []string{"--provider=cursor", "--profile=default", "--allow-keychain-prompt", "--format=json-v2"}
	var firstOut, firstErr bytes.Buffer
	first := executeWithAdapterAt(t.Context(), args, &firstOut, &firstErr, "test", now, adapter)
	var secondOut, secondErr bytes.Buffer
	second := executeWithAdapterAt(t.Context(), args, &secondOut, &secondErr, "test", now, adapter)
	var v1Out, v1Err bytes.Buffer
	v1 := executeWithAdapterAt(t.Context(), []string{"--provider=cursor", "--profile=default", "--allow-keychain-prompt", "--format=json"}, &v1Out, &v1Err, "test", now, adapter)

	if first != 3 || second != 3 || v1 != 3 || requests.Load() != 3 {
		t.Fatalf("codes=%d/%d/%d requests=%d first=%q second=%q v1=%q stderr=%q/%q/%q", first, second, v1, requests.Load(), firstOut.String(), secondOut.String(), v1Out.String(), firstErr.String(), secondErr.String(), v1Err.String())
	}
	firstEnvelope := decodeV2Raw(t, firstOut.String())
	secondEnvelope := decodeV2Raw(t, secondOut.String())
	firstObservations, _ := firstEnvelope["observations"].([]any)
	secondObservations, _ := secondEnvelope["observations"].([]any)
	if len(firstObservations) != 1 || len(secondObservations) != 1 {
		t.Fatalf("observations first=%v second=%v", firstObservations, secondObservations)
	}
	firstObservation, _ := firstObservations[0].(map[string]any)
	secondObservation, _ := secondObservations[0].(map[string]any)
	if firstObservation["observed_at"] != secondObservation["observed_at"] {
		t.Fatalf("observed_at changed first=%v second=%v", firstObservation["observed_at"], secondObservation["observed_at"])
	}
	assertRound5TypedPlanDiagnostic(t, firstOut.String(), now)
	assertRound5TypedPlanDiagnostic(t, secondOut.String(), now)
	if bytes.Contains(v1Out.Bytes(), []byte("failure_kind")) || bytes.Contains(v1Out.Bytes(), []byte("provider_retry_at")) {
		t.Fatalf("v1 exposed typed cache metadata: %q", v1Out.String())
	}
}

type round5CancelAfterCacheAdapter struct {
	runtimeAdapter
	cancel context.CancelFunc
}

func (a round5CancelAfterCacheAdapter) ObserveWithCache(ctx context.Context, request evidence.Request, policy cache.Policy) (cache.Result, error) {
	result, err := a.runtimeAdapter.ObserveWithCache(ctx, request, policy)
	a.cancel()
	return result, err
}

func TestExecuteJSONV2_cancellationAfterStaleFallbackPreservesOriginatingRefreshFailure(t *testing.T) {
	now := fixedCLINow()
	var status atomic.Int32
	status.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if status.Load() == http.StatusOK {
			_, _ = w.Write([]byte(`{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":1}}}`))
			return
		}
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	adapter := seedCodexForRetryDiagnosticTest(t, now, server)
	status.Store(http.StatusTooManyRequests)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceling := round5CancelAfterCacheAdapter{runtimeAdapter: adapter, cancel: cancel}
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(ctx, []string{"--provider=codex", "--profile=default", "--refresh", "--stale-on-error", "--format=json-v2"}, &stdout, &stderr, "test", now, canceling)

	envelope := decodeV2Raw(t, stdout.String())
	observations, _ := envelope["observations"].([]any)
	diagnostics, _ := envelope["diagnostics"].([]any)
	if code != 130 || len(observations) != 1 || len(diagnostics) != 2 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	observation, _ := observations[0].(map[string]any)
	if observation["freshness"] != string(evidence.FreshStale) {
		t.Fatalf("observation=%v stdout=%q", observation, stdout.String())
	}
	wantRetryAt := now.Add(30 * time.Second).Format(time.RFC3339Nano)
	var cancellation, originating map[string]any
	for _, value := range diagnostics {
		diagnostic, _ := value.(map[string]any)
		switch diagnostic["category"] {
		case diagnosticCancellation:
			cancellation = diagnostic
		case diagnosticQuotaCollectionFailure:
			originating = diagnostic
		}
	}
	if cancellation == nil || originating == nil {
		t.Fatalf("diagnostics=%v stdout=%q", diagnostics, stdout.String())
	}
	if _, hasRetryAt := cancellation["retry_at"]; hasRetryAt {
		t.Fatalf("cancellation carried retry_at: %v", cancellation)
	}
	if _, hasProviderRetryAt := cancellation["provider_retry_at"]; hasProviderRetryAt {
		t.Fatalf("cancellation carried provider_retry_at: %v", cancellation)
	}
	if originating["failure_kind"] != cache.FailureDetailRateLimited || originating["retry_at"] != wantRetryAt || originating["provider_retry_at"] != wantRetryAt {
		t.Fatalf("originating diagnostic=%v want retry_at=%q", originating, wantRetryAt)
	}
}

func assertRound5SelectionFailureDiagnostics(t *testing.T, output string, now time.Time, provider evidence.Provider) {
	t.Helper()
	envelope := decodeV2Raw(t, output)
	observations, _ := envelope["observations"].([]any)
	diagnostics, _ := envelope["diagnostics"].([]any)
	if len(observations) != 0 {
		t.Fatalf("observations=%v stdout=%q", observations, output)
	}
	wantRetryAt := now.Add(30 * time.Second).Format(time.RFC3339Nano)
	var typedPlan, invalid bool
	for _, value := range diagnostics {
		diagnostic, _ := value.(map[string]any)
		if diagnostic["provider"] == string(provider) && diagnostic["scope"] == "plan" && diagnostic["failure_kind"] == cache.FailureDetailRateLimited && diagnostic["provider_retry_at"] == wantRetryAt {
			typedPlan = true
		}
		if diagnostic["provider"] == string(provider) && diagnostic["category"] == diagnosticInvalidSelection {
			invalid = true
			if _, hasRetryAt := diagnostic["retry_at"]; hasRetryAt {
				t.Fatalf("invalid_selection carried retry_at: %v", diagnostic)
			}
			if _, hasProviderRetryAt := diagnostic["provider_retry_at"]; hasProviderRetryAt {
				t.Fatalf("invalid_selection carried provider_retry_at: %v", diagnostic)
			}
		}
	}
	if !typedPlan || !invalid {
		t.Fatalf("typedPlan=%v invalid=%v diagnostics=%v stdout=%q", typedPlan, invalid, diagnostics, output)
	}
}

func TestExecuteJSONV2_cursorSelectionFailurePreservesSupplementalDiagnostic(t *testing.T) {
	now := fixedCLINow()
	adapter, requests := round5CursorRateLimitedPlanAdapter(t, now, nil)
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=cursor", "--profile=default", "--window=absent", "--cache=off", "--allow-keychain-prompt", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 2 || requests.Load() != 3 {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
	assertRound5SelectionFailureDiagnostics(t, stdout.String(), now, "cursor")
}

func TestExecuteJSONV2_mixedCursorSelectionFailurePreservesSupplementalDiagnostic(t *testing.T) {
	now := fixedCLINow()
	adapter, requests := round5CursorRateLimitedPlanAdapter(t, now, nil)
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--all", "--window=absent", "--cache=off", "--allow-keychain-prompt", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 1 || requests.Load() != 3 {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
	assertRound5SelectionFailureDiagnostics(t, stdout.String(), now, "cursor")
}
