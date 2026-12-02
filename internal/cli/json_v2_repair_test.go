package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/cursor"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

type legacyCancelSuccessAdapter struct {
	cancel      context.CancelFunc
	observation evidence.Observation
	calls       int
}

func (a *legacyCancelSuccessAdapter) Observe(context.Context, evidence.Request) (evidence.Observation, error) {
	a.calls++
	a.cancel()
	return a.observation, nil
}

func decodeV2Raw(t *testing.T, output string) map[string]any {
	t.Helper()
	var envelope map[string]any
	if err := json.Unmarshal([]byte(output), &envelope); err != nil {
		t.Fatalf("decode json-v2: %v\n%s", err, output)
	}
	return envelope
}

func TestExecuteJSONV2_cancellationAppliesWindowSelectionAndPace(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	resetAt := now.Add(7 * 24 * time.Hour)
	duration := 7 * 24 * time.Hour
	observation.Windows[1].Limits[0].ResetAt = &resetAt
	observation.Windows[1].Limits[0].Duration = &duration
	ctx, cancel := context.WithCancel(t.Context())
	adapter := &v2CancelSuccessAdapter{cancel: cancel, observation: observation}
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(ctx, []string{"--provider=codex", "--profile=default", "--window=weekly", "--cache=off", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	envelope := decodeV2Raw(t, stdout.String())
	observations, _ := envelope["observations"].([]any)
	diagnostics, _ := envelope["diagnostics"].([]any)
	if code != 130 || len(observations) != 1 || len(diagnostics) != 1 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	diagnostic, _ := diagnostics[0].(map[string]any)
	if diagnostic["category"] != diagnosticCancellation {
		t.Fatalf("diagnostics=%v", diagnostics)
	}
	observationJSON, _ := observations[0].(map[string]any)
	windows, _ := observationJSON["windows"].([]any)
	if len(windows) != 1 {
		t.Fatalf("windows=%v stdout=%q", windows, stdout.String())
	}
	window, _ := windows[0].(map[string]any)
	if window["id"] != "weekly" || window["pace"] == nil {
		t.Fatalf("window=%v stdout=%q", window, stdout.String())
	}
}

func TestExecuteJSONV2_cancellationHonorsFreshOnlySelection(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	observation.Freshness = evidence.FreshStale
	ctx, cancel := context.WithCancel(t.Context())
	adapter := &v2CancelSuccessAdapter{cancel: cancel, observation: observation}
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(ctx, []string{"--provider=codex", "--profile=default", "--freshness=fresh", "--cache=off", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	envelope := decodeV2Raw(t, stdout.String())
	observations, _ := envelope["observations"].([]any)
	diagnostics, _ := envelope["diagnostics"].([]any)
	if code != 130 || len(observations) != 0 || len(diagnostics) != 1 || envelope["outcome"] != string(evidence.OutcomeUnavailable) {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	diagnostic, _ := diagnostics[0].(map[string]any)
	if diagnostic["category"] != diagnosticCancellation {
		t.Fatalf("diagnostics=%v", diagnostics)
	}
}

func TestExecuteLegacyJSON_cancellationAfterCacheOffPartialCollectionPreservesOutput(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	observation.Outcome = evidence.OutcomePartial
	observation.Failures = []evidence.Failure{{Scope: "model", Message: "source field unavailable"}}
	args := []string{"--provider=codex", "--profile=default", "--window=weekly", "--cache=off", "--format=json"}
	var baselineOut, baselineErr bytes.Buffer
	baselineCode := executeWithAdapterAt(t.Context(), args, &baselineOut, &baselineErr, "test", now, &v2CacheFixtureAdapter{result: cache.Result{Observation: observation}})
	if baselineCode != 3 {
		t.Fatalf("baseline code=%d stdout=%q stderr=%q", baselineCode, baselineOut.String(), baselineErr.String())
	}

	ctx, cancel := context.WithCancel(t.Context())
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(ctx, args, &stdout, &stderr, "test", now, &v2CancelSuccessAdapter{cancel: cancel, observation: observation})

	if code != 3 || stdout.String() != baselineOut.String() || stderr.String() != baselineErr.String() {
		t.Fatalf("code=%d stdout=%q stderr=%q baseline=%q/%q", code, stdout.String(), stderr.String(), baselineOut.String(), baselineErr.String())
	}
}

func TestExecuteLegacyFormats_cancellationAfterUncachedCompleteCollectionPreservesOutput(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	for _, format := range []string{"compact", "json", "toon"} {
		t.Run(format, func(t *testing.T) {
			args := []string{"--provider=codex", "--profile=default", "--window=weekly", "--format=" + format}
			var baselineOut, baselineErr bytes.Buffer
			baselineCode := executeWithAdapterAt(t.Context(), args, &baselineOut, &baselineErr, "test", now, &fixtureAdapter{observation: observation})
			if baselineCode != 0 {
				t.Fatalf("baseline code=%d stdout=%q stderr=%q", baselineCode, baselineOut.String(), baselineErr.String())
			}

			ctx, cancel := context.WithCancel(t.Context())
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(ctx, args, &stdout, &stderr, "test", now, &legacyCancelSuccessAdapter{cancel: cancel, observation: observation})

			if code != 130 || stdout.String() != baselineOut.String() || stderr.String() != "remainder: interrupted\n" {
				t.Fatalf("code=%d stdout=%q stderr=%q baseline=%q", code, stdout.String(), stderr.String(), baselineOut.String())
			}
		})
	}
}

func TestExecuteLegacyValue_cancellationAfterUncachedCollectionPreservesOutput(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	args := []string{"value", "--provider=codex", "--profile=default", "--window=weekly", "--field=remaining"}
	var baselineOut, baselineErr bytes.Buffer
	baselineCode := executeWithAdapterAt(t.Context(), args, &baselineOut, &baselineErr, "test", now, &fixtureAdapter{observation: observation})
	if baselineCode != 0 {
		t.Fatalf("baseline code=%d stdout=%q stderr=%q", baselineCode, baselineOut.String(), baselineErr.String())
	}

	ctx, cancel := context.WithCancel(t.Context())
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(ctx, args, &stdout, &stderr, "test", now, &legacyCancelSuccessAdapter{cancel: cancel, observation: observation})

	if code != 130 || stdout.String() != baselineOut.String() || stderr.String() != "remainder: interrupted\n" {
		t.Fatalf("code=%d stdout=%q stderr=%q baseline=%q", code, stdout.String(), stderr.String(), baselineOut.String())
	}
}

func TestExecuteLegacyFormats_zeroWindowPartialObservationEncodesNull(t *testing.T) {
	now := fixedCLINow()
	observation := publishedFixtureObservation(now)
	observation.Outcome = evidence.OutcomePartial
	observation.Windows = nil
	observation.Failures = []evidence.Failure{{Scope: "model", Message: "source field unavailable"}}
	wantJSON := `{"schema_version":"v1","provider":"codex","profile":"default","account":{"last_observed":"acct-example","binding":"verified"},"source":{"kind":"native_file_http","name":"codex_auth_json"},"observed_at":"2026-09-09T16:00:00Z","freshness":"fresh","outcome":"partial","windows":null,"failures":[{"scope":"model","message":"source field unavailable"}]}` + "\n"
	wantTOON := "account:\n  binding: verified\n  last_observed: acct-example\nfailures[1]{message,scope}:\n  source field unavailable,model\nfreshness: fresh\nobserved_at: \"2026-09-09T16:00:00Z\"\noutcome: partial\nprofile: default\nprovider: codex\nschema_version: v1\nsource:\n  kind: native_file_http\n  name: codex_auth_json\nwindows: null\n"
	for _, test := range []struct {
		format string
		want   string
	}{
		{format: "json", want: wantJSON},
		{format: "toon", want: wantTOON},
	} {
		t.Run(test.format, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=" + test.format}, &stdout, &stderr, "test", now, &fixtureAdapter{observation: observation})
			if code != 3 || stdout.String() != test.want || stderr.String() != "remainder: partial evidence\n" {
				t.Fatalf("code=%d stdout=%q stderr=%q want=%q", code, stdout.String(), stderr.String(), test.want)
			}
		})
	}
}

func TestExecuteJSONV2_cursorSupplementalPlanRateLimitPreservesTypedDiagnostic(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Cursor source is unsupported")
	}
	now := fixedCLINow()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch filepath.Base(r.URL.Path) {
		case "GetCurrentPeriodUsage":
			_, _ = w.Write([]byte(`{"billingCycleStart":"2026-08-15T00:00:00Z","billingCycleEnd":"2026-09-15T00:00:00Z","planUsage":{"totalPercentUsed":25,"autoPercentUsed":50,"apiPercentUsed":0},"spendLimitUsage":{"individualLimit":2000,"individualRemaining":1250,"individualUsed":750}}`))
		case "GetPlanInfo":
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		case "GetSandUsageStatus":
			_, _ = w.Write([]byte(`{}`))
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
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=cursor", "--profile=default", "--cache=off", "--allow-keychain-prompt", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	envelope := decodeV2Envelope(t, stdout.String())
	if code != 3 || requests.Load() != 3 || len(envelope.Observations) != 1 || envelope.Observations[0].Outcome != "partial" {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
	wantRetryAt := now.Add(30 * time.Second).Format(time.RFC3339Nano)
	found := false
	for _, diagnostic := range envelope.Diagnostics {
		if diagnostic.Scope == "plan" && diagnostic.FailureKind == "rate_limited" && diagnostic.ProviderRetryAt == wantRetryAt {
			found = true
		}
	}
	if !found {
		t.Fatalf("diagnostics=%+v stdout=%q", envelope.Diagnostics, stdout.String())
	}
	if strings.Contains(stdout.String(), "synthetic-cursor-token") || strings.Contains(stderr.String(), "synthetic-cursor-token") {
		t.Fatalf("credential leaked stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

type backoffWriteFailureSource struct {
	binding cache.Binding
	store   *cache.Store
	now     time.Time
	calls   int
}

func (s *backoffWriteFailureSource) CacheBinding(context.Context, evidence.Request) (cache.Binding, error) {
	return s.binding, nil
}

func (s *backoffWriteFailureSource) Observe(context.Context, evidence.Request) (evidence.Observation, error) {
	s.calls++
	if err := os.Mkdir(s.store.SnapshotPath(s.binding), 0o700); err != nil {
		return evidence.Observation{}, err
	}
	return evidence.Observation{}, &cache.FetchError{Kind: cache.FailureTransient, Detail: cache.FailureDetailRateLimited, RetryAt: s.now.Add(30 * time.Second), Err: errors.New("synthetic rate limit")}
}

func TestExecuteJSONV2_backoffSnapshotWriteFailureAddsCacheWarning(t *testing.T) {
	now := fixedCLINow()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := cache.Binding{Provider: "codex", Profile: "default", ResponseBoundary: "usage", SourceKind: "native_file_http", SourceName: "codex_auth_json", CredentialFingerprint: "synthetic"}
	source := &backoffWriteFailureSource{binding: binding, store: store, now: now}
	adapter := runtimeAdapter{codex: source, newStore: func() (*cache.Store, error) { return store, nil }}
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	envelope := decodeV2Envelope(t, stdout.String())
	if code != 1 || source.calls != 1 {
		t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, source.calls, stdout.String(), stderr.String())
	}
	var cacheWarning, typedFailure bool
	for _, diagnostic := range envelope.Diagnostics {
		cacheWarning = cacheWarning || diagnostic.Category == diagnosticCacheWarning
		typedFailure = typedFailure || diagnostic.FailureKind == "rate_limited"
	}
	if !cacheWarning || !typedFailure {
		t.Fatalf("diagnostics=%+v stdout=%q", envelope.Diagnostics, stdout.String())
	}
}

func seedCodexForRetryDiagnosticTest(t *testing.T, now time.Time, server *httptest.Server) runtimeAdapter {
	t.Helper()
	adapter := failureRuntimeAdapter(t, server, now)
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	if code != 0 {
		t.Fatalf("seed code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	return adapter
}

func assertRetryAttributionDiagnostics(t *testing.T, output string, provider string, wantRetryAt string) {
	t.Helper()
	envelope := decodeV2Raw(t, output)
	observations, _ := envelope["observations"].([]any)
	diagnostics, _ := envelope["diagnostics"].([]any)
	if len(observations) != 0 {
		t.Fatalf("observations=%v stdout=%q", observations, output)
	}
	originating := 0
	selections := 0
	for _, value := range diagnostics {
		diagnostic, _ := value.(map[string]any)
		_, hasRetryAt := diagnostic["retry_at"]
		_, hasProviderRetryAt := diagnostic["provider_retry_at"]
		isOriginating := diagnostic["category"] == diagnosticQuotaCollectionFailure && diagnostic["failure_kind"] == cache.FailureDetailRateLimited
		if isOriginating {
			if diagnostic["provider"] == provider {
				originating++
			}
			if diagnostic["retry_at"] != wantRetryAt || diagnostic["provider_retry_at"] != wantRetryAt {
				t.Fatalf("originating diagnostic=%v stdout=%q", diagnostic, output)
			}
		} else if hasRetryAt || hasProviderRetryAt {
			t.Fatalf("unrelated diagnostic inherited retry metadata: %v stdout=%q", diagnostic, output)
		}
		if diagnostic["category"] == diagnosticInvalidSelection && diagnostic["provider"] == provider {
			selections++
		}
	}
	if originating != 1 || selections != 1 {
		t.Fatalf("originating=%d selections=%d diagnostics=%v stdout=%q", originating, selections, diagnostics, output)
	}
}

func TestDiagnosticForError_nonCollectionFailuresIgnoreCacheRetryMetadata(t *testing.T) {
	now := fixedCLINow()
	retryAt := now.Add(30 * time.Second)
	result := cache.Result{RetryAt: &retryAt, ProviderRetryAt: &retryAt}
	request := evidence.Request{Provider: "codex", Profile: "default"}
	for _, err := range []error{context.Canceled, evidence.ErrInvalidSelection, evidence.ErrNoMatch, evidence.ErrStale, cache.ErrUnavailable, ErrUnavailable, errors.New("unknown")} {
		diagnostic := diagnosticForError(request, err, result)
		if diagnostic.RetryAt != nil || diagnostic.ProviderRetryAt != nil {
			t.Fatalf("err=%v diagnostic=%+v", err, diagnostic)
		}
	}
	warning := cacheWarningDiagnostic(request, cache.WarningBackoffNotPersisted)
	if warning.RetryAt != nil || warning.ProviderRetryAt != nil {
		t.Fatalf("cache warning diagnostic=%+v", warning)
	}
}

func TestExecuteJSONV2_retryDeadlinesDoNotAttributeToInvalidSelection(t *testing.T) {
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
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--refresh", "--stale-on-error", "--window=absent", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 2 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	assertRetryAttributionDiagnostics(t, stdout.String(), "codex", now.Add(30*time.Second).Format(time.RFC3339Nano))
}

func TestExecuteJSONV2_mixedRetryDeadlinesDoNotAttributeToInvalidSelection(t *testing.T) {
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
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(t.Context(), []string{"--all", "--refresh", "--stale-on-error", "--window=absent", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	if code != 1 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	assertRetryAttributionDiagnostics(t, stdout.String(), "codex", now.Add(30*time.Second).Format(time.RFC3339Nano))
}

func TestExecuteJSONV2_mixedCancellationDoesNotCarryCollectionRetryMetadata(t *testing.T) {
	now := fixedCLINow()
	ctx, cancel := context.WithCancel(t.Context())
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		cancel()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	adapter := failureRuntimeAdapter(t, server, now)
	adapter.claude = nil
	var stdout, stderr bytes.Buffer

	code := executeWithAdapterAt(ctx, []string{"--all", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)

	envelope := decodeV2Raw(t, stdout.String())
	observations, _ := envelope["observations"].([]any)
	diagnostics, _ := envelope["diagnostics"].([]any)
	if code != 130 || len(observations) != 0 || requests.Load() != 1 {
		t.Fatalf("code=%d requests=%d stdout=%q stderr=%q", code, requests.Load(), stdout.String(), stderr.String())
	}
	var cancellation map[string]any
	for _, value := range diagnostics {
		diagnostic, _ := value.(map[string]any)
		if diagnostic["category"] == diagnosticCancellation && diagnostic["provider"] == "codex" && diagnostic["profile"] == "default" {
			cancellation = diagnostic
		}
	}
	if cancellation == nil || cancellation["origin"] != "cli" {
		t.Fatalf("missing Codex CLI cancellation diagnostics=%v stdout=%q", diagnostics, stdout.String())
	}
	if _, hasRetryAt := cancellation["retry_at"]; hasRetryAt {
		t.Fatalf("cancellation carried retry_at: %v stdout=%q", cancellation, stdout.String())
	}
	if _, hasProviderRetryAt := cancellation["provider_retry_at"]; hasProviderRetryAt {
		t.Fatalf("cancellation carried provider_retry_at: %v stdout=%q", cancellation, stdout.String())
	}
}

func TestExecuteJSONV2_cursorStoreTimeoutReportsRetryBeforeImmediateBackoff(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("Cursor source is unsupported")
	}
	now := fixedCLINow()
	clock := func() time.Time { return now }
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch filepath.Base(r.URL.Path) {
		case "GetCurrentPeriodUsage":
			_, _ = w.Write([]byte(`{"billingCycleStart":"2026-08-15T00:00:00Z","billingCycleEnd":"2026-09-15T00:00:00Z","planUsage":{"totalPercentUsed":25,"autoPercentUsed":50,"apiPercentUsed":0},"spendLimitUsage":{"individualLimit":2000,"individualRemaining":1250,"individualUsed":750}}`))
		case "GetPlanInfo":
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Fatalf("unexpected Cursor RPC %q", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	directory := t.TempDir()
	options := cursor.Options{Endpoint: server.URL, Client: server.Client(), Timeout: time.Second, Now: clock}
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
	store := cache.New(filepath.Join(directory, "cache"), cache.Options{Now: clock, OperationTimeout: 100 * time.Millisecond})
	adapter := runtimeAdapter{cursor: cursor.New(options), newStore: func() (*cache.Store, error) { return store, nil }}
	args := []string{"--provider=cursor", "--profile=default", "--allow-keychain-prompt", "--format=json-v2"}
	var stdout, stderr bytes.Buffer

	first := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
	firstEnvelope := decodeV2Envelope(t, stdout.String())
	stdout.Reset()
	stderr.Reset()
	second := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
	secondEnvelope := decodeV2Envelope(t, stdout.String())

	wantRetryAt := now.Add(time.Second).Format(time.RFC3339Nano)
	if first != 1 || second != 1 || requests.Load() != 2 {
		t.Fatalf("codes=%d/%d requests=%d stdout=%q stderr=%q", first, second, requests.Load(), stdout.String(), stderr.String())
	}
	if len(firstEnvelope.Observations) != 0 || len(firstEnvelope.Diagnostics) != 1 {
		t.Fatalf("first envelope=%+v", firstEnvelope)
	}
	firstDiagnostic := firstEnvelope.Diagnostics[0]
	if firstDiagnostic.Category != diagnosticQuotaCollectionFailure || firstDiagnostic.Origin != "provider" || firstDiagnostic.Scope != "collection" || firstDiagnostic.FailureKind != "transient" || firstDiagnostic.RetryAt != wantRetryAt {
		t.Fatalf("first diagnostic=%+v want retry_at=%q", firstDiagnostic, wantRetryAt)
	}
	if len(secondEnvelope.Observations) != 0 || len(secondEnvelope.Diagnostics) != 1 {
		t.Fatalf("second envelope=%+v", secondEnvelope)
	}
	secondDiagnostic := secondEnvelope.Diagnostics[0]
	if secondDiagnostic.Category != diagnosticQuotaCollectionFailure || secondDiagnostic.Origin != "cache" || secondDiagnostic.Scope != "refresh" || secondDiagnostic.FailureKind != "transient" || secondDiagnostic.RetryAt != wantRetryAt || secondDiagnostic.ProviderRetryAt != "" {
		t.Fatalf("second diagnostic=%+v want retry_at=%q", secondDiagnostic, wantRetryAt)
	}
}
