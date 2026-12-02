package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/claude"
	"github.com/douglasjarquin/remainder/internal/codex"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func sourceBindingCodexAdapter(t *testing.T, now time.Time, token string) (runtimeAdapter, *cache.Store, *atomic.Int32, string) {
	t.Helper()
	return sourceBindingCodexAdapterWithResponse(t, now, token, `{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":1,"limit_window_seconds":18000},"secondary_window":{"used_percent":2,"limit_window_seconds":604800}},"additional_rate_limits":[{"metered_feature":"gpt-test","limit_name":"Test model","rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":3600}}}]}`)
}

func sourceBindingCodexAdapterWithResponse(t *testing.T, now time.Time, token, responseBody string) (runtimeAdapter, *cache.Store, *atomic.Int32, string) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(responseBody))
	}))
	t.Cleanup(server.Close)
	directory := t.TempDir()
	authFile := filepath.Join(directory, "auth.json")
	if err := os.WriteFile(authFile, []byte(fmt.Sprintf(`{"tokens":{"access_token":%q,"account_id":"acct-test"}}`, token)), 0o600); err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return now }
	store := cache.New(filepath.Join(directory, "cache"), cache.Options{Now: clock})
	adapter := runtimeAdapter{
		codex:    codex.New(codex.Options{AuthFile: authFile, Endpoints: []string{server.URL}, Client: server.Client(), Timeout: time.Second, Now: clock}),
		newStore: func() (*cache.Store, error) { return store, nil },
	}
	return adapter, store, &requests, authFile
}

func sourceBindingOutput(t *testing.T, adapter runtimeAdapter, now time.Time, extra ...string) (int, string) {
	t.Helper()
	args := []string{"--provider=codex", "--profile=default", "--format=json-v2"}
	args = append(args, extra...)
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), args, &stdout, &stderr, "test", now, adapter)
	if stderr.Len() != 0 {
		t.Fatalf("stderr=%q stdout=%q", stderr.String(), stdout.String())
	}
	return code, stdout.String()
}

func sourceBindingFacts(t *testing.T, output string) (string, map[string]any) {
	t.Helper()
	envelope := decodeV2Raw(t, output)
	metadata, _ := envelope["observation_metadata"].([]any)
	if len(metadata) != 1 {
		t.Fatalf("observation_metadata=%v stdout=%q", envelope["observation_metadata"], output)
	}
	item, _ := metadata[0].(map[string]any)
	binding, _ := item["source_binding"].(map[string]any)
	reference, _ := binding["reference"].(string)
	if binding["status"] != "established" || !strings.HasPrefix(reference, "sbv1_") || len(reference) != len("sbv1_")+64 {
		t.Fatalf("source_binding=%v stdout=%q", binding, output)
	}
	windows, _ := item["windows"].(map[string]any)
	return reference, windows
}

type replacingCodexSource struct {
	inner    nativeAdapter
	authFile string
	replaced bool
}

func (s *replacingCodexSource) Observe(ctx context.Context, request evidence.Request) (evidence.Observation, error) {
	return s.inner.Observe(ctx, request)
}

func (s *replacingCodexSource) ObserveWithBinding(ctx context.Context, request evidence.Request) (evidence.Observation, cache.Binding, bool, error) {
	observer, ok := s.inner.(bindingObservingAdapter)
	if !ok {
		return evidence.Observation{}, cache.Binding{}, false, fmt.Errorf("inner source lacks read-time binding")
	}
	return observer.ObserveWithBinding(ctx, request)
}

func (s *replacingCodexSource) CacheBinding(ctx context.Context, request evidence.Request) (cache.Binding, error) {
	binding, err := s.inner.CacheBinding(ctx, request)
	if err == nil && !s.replaced {
		s.replaced = true
		if writeErr := os.WriteFile(s.authFile, []byte(`{"tokens":{"access_token":"replacement-secret","account_id":"acct-test"}}`), 0o600); writeErr != nil {
			return cache.Binding{}, writeErr
		}
	}
	return binding, err
}

func TestExecuteJSONV2_CredentialReplacementDuringRefreshIsUnknownAndNotPersisted(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests, authFile := sourceBindingCodexAdapter(t, now, "synthetic-secret")
	initial, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	adapter.codex = &replacingCodexSource{inner: adapter.codex, authFile: authFile}

	code, output := sourceBindingOutput(t, adapter, now)
	if code != 0 || requests.Load() != 1 {
		t.Fatalf("code=%d requests=%d stdout=%q", code, requests.Load(), output)
	}
	envelope := decodeV2Raw(t, output)
	metadata, _ := envelope["observation_metadata"].([]any)
	item, _ := metadata[0].(map[string]any)
	binding, _ := item["source_binding"].(map[string]any)
	if binding["status"] != "unknown" {
		t.Fatalf("replacement source_binding=%v stdout=%q", binding, output)
	}
	if _, err := os.Stat(store.SnapshotPath(initial)); !os.IsNotExist(err) {
		t.Fatalf("mismatched observation persisted under initial binding: %v", err)
	}
}

func assertCodexDualProviderIdentifiers(t *testing.T, windows map[string]any) {
	t.Helper()
	model, _ := windows["model_gpt-test_window_3600"].(map[string]any)
	identifiers, _ := model["provider_identifiers"].([]any)
	if len(identifiers) != 2 {
		t.Fatalf("provider_identifiers=%v windows=%v", model["provider_identifiers"], windows)
	}
	first, _ := identifiers[0].(map[string]any)
	second, _ := identifiers[1].(map[string]any)
	if first["field"] != "metered_feature" || first["value"] != "gpt-test" || second["field"] != "limit_name" || second["value"] != "Test model" {
		t.Fatalf("provider_identifiers=%v", identifiers)
	}
	if model["provider_identifier"] != "gpt-test" {
		t.Fatalf("display provider_identifier=%v", model["provider_identifier"])
	}
}

func assertCodexAbsentSecondaryMetadata(t *testing.T, label, output string, windows map[string]any) {
	t.Helper()
	observed, _ := windows["code_review_five_hour"].(map[string]any)
	observedApplicability, _ := observed["applicability"].(map[string]any)
	if observed["category"] != "restriction" || observedApplicability["kind"] != "feature" || observedApplicability["subject"] != "code_review" {
		t.Fatalf("%s observed code-review metadata=%v stdout=%q", label, observed, output)
	}
	placeholder, _ := windows["code_review_weekly"].(map[string]any)
	placeholderApplicability, _ := placeholder["applicability"].(map[string]any)
	if placeholderApplicability["kind"] != "unknown" {
		t.Fatalf("%s absent code-review applicability=%v stdout=%q", label, placeholderApplicability, output)
	}
	if subject, exists := placeholderApplicability["subject"]; exists {
		t.Fatalf("%s absent code-review applicability subject=%v stdout=%q", label, subject, output)
	}
	if sources, exists := placeholder["source_identifiers"]; exists {
		sourceList, _ := sources.([]any)
		if len(sourceList) != 0 {
			t.Fatalf("%s absent code-review source identifiers=%v stdout=%q", label, sources, output)
		}
	}
	model, _ := windows["model_gpt-test_window_3600"].(map[string]any)
	modelApplicability, _ := model["applicability"].(map[string]any)
	modelSources, _ := model["source_identifiers"].([]any)
	if model["category"] != "restriction" || modelApplicability["kind"] != "unknown" || len(modelSources) != 1 || modelSources[0] != "additional_rate_limits[0].rate_limit.primary_window" {
		t.Fatalf("%s model metadata=%v stdout=%q", label, model, output)
	}
	assertCodexDualProviderIdentifiers(t, windows)
}

func TestExecuteJSONV2_CodexAbsentWindowMetadataSurvivesCacheHit(t *testing.T) {
	now := fixedCLINow()
	response := `{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":1,"limit_window_seconds":18000},"secondary_window":{"used_percent":2,"limit_window_seconds":604800}},"code_review_rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000}},"additional_rate_limits":[{"metered_feature":"gpt-test","limit_name":"Test model","rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":3600}}}]}`
	adapter, _, requests, _ := sourceBindingCodexAdapterWithResponse(t, now, "synthetic-secret", response)

	code, live := sourceBindingOutput(t, adapter, now, "--refresh")
	if code != 0 || requests.Load() != 1 {
		t.Fatalf("refresh code=%d requests=%d stdout=%q", code, requests.Load(), live)
	}
	liveReference, liveWindows := sourceBindingFacts(t, live)
	assertCodexAbsentSecondaryMetadata(t, "refresh", live, liveWindows)

	before := requests.Load()
	code, cached := sourceBindingOutput(t, adapter, now, "--cache=only")
	if code != 0 || requests.Load() != before {
		t.Fatalf("cache-only code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
	}
	cachedReference, cachedWindows := sourceBindingFacts(t, cached)
	if cachedReference != liveReference {
		t.Fatalf("cache-only reference %q != refresh reference %q", cachedReference, liveReference)
	}
	assertCodexAbsentSecondaryMetadata(t, "cache-only", cached, cachedWindows)
}

func TestExecuteJSONV2_SourceBindingStableAcrossLiveAndCacheAndDistinctAcrossRevisions(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests, authFile := sourceBindingCodexAdapter(t, now, "synthetic-secret")

	code, live := sourceBindingOutput(t, adapter, now)
	if code != 0 || requests.Load() != 1 {
		t.Fatalf("live code=%d requests=%d stdout=%q", code, requests.Load(), live)
	}
	liveReference, liveWindows := sourceBindingFacts(t, live)
	weekly, _ := liveWindows["weekly"].(map[string]any)
	if weekly["category"] != "restriction" || weekly["applicability"].(map[string]any)["kind"] != "unknown" || weekly["pool"].(map[string]any)["status"] != "unknown" {
		t.Fatalf("weekly metadata=%v stdout=%q", weekly, live)
	}

	before := requests.Load()
	code, cached := sourceBindingOutput(t, adapter, now, "--cache=only")
	if code != 0 || requests.Load() != before {
		t.Fatalf("cache code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
	}
	cachedReference, cachedWindows := sourceBindingFacts(t, cached)
	if cachedReference != liveReference {
		t.Fatalf("cache reference %q != live reference %q", cachedReference, liveReference)
	}
	if fmt.Sprint(cachedWindows["weekly"]) != fmt.Sprint(liveWindows["weekly"]) {
		t.Fatalf("cache window metadata=%v live=%v", cachedWindows["weekly"], liveWindows["weekly"])
	}
	assertCodexDualProviderIdentifiers(t, liveWindows)
	assertCodexDualProviderIdentifiers(t, cachedWindows)

	binding, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	cacheKey := filepath.Base(filepath.Dir(store.SnapshotPath(binding)))
	if liveReference == cacheKey || liveReference == binding.CredentialFingerprint {
		t.Fatalf("reference exposes an internal cache or credential fingerprint: %q", liveReference)
	}
	for _, forbidden := range []string{authFile, "synthetic-secret", binding.CredentialFingerprint, cacheKey} {
		if strings.Contains(live, forbidden) || strings.Contains(cached, forbidden) {
			t.Fatalf("output exposes %q\nlive=%q\ncache=%q", forbidden, live, cached)
		}
	}

	info, err := os.Stat(authFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authFile, []byte(`{"tokens":{"access_token":"replaced-secret!","account_id":"acct-test"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(authFile, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	replacedBinding, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 0; replacedBinding == binding && attempt < 20; attempt++ {
		time.Sleep(2 * time.Millisecond)
		if err := os.WriteFile(authFile, []byte(`{"tokens":{"access_token":"replaced-secret!","account_id":"acct-test"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(authFile, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		replacedBinding, err = adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
		if err != nil {
			t.Fatal(err)
		}
	}
	if replacedBinding == binding {
		t.Fatal("same-size mtime-restored rewrite did not advance the revision fingerprint")
	}
	before = requests.Load()
	var staleOut, staleErr bytes.Buffer
	staleCode := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2", "--cache=only"}, &staleOut, &staleErr, "test", now, adapter)
	if requests.Load() != before || strings.Contains(staleOut.String(), liveReference) {
		t.Fatalf("same-size mtime-restored cache-only served stale revision: code=%d requests=%d before=%d stdout=%q stderr=%q", staleCode, requests.Load(), before, staleOut.String(), staleErr.String())
	}
	code, replaced := sourceBindingOutput(t, adapter, now, "--refresh")
	if code != 0 {
		t.Fatalf("replaced code=%d stdout=%q", code, replaced)
	}
	replacedReference, _ := sourceBindingFacts(t, replaced)
	if replacedReference == liveReference {
		t.Fatalf("replaced credential kept reference %q", replacedReference)
	}
}

func TestExecuteJSONV2_SourceBindingUnknownWithoutEstablishedBinding(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	adapter := &fixtureAdapter{observation: observation}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2"}, &stdout, &stderr, "test", now, adapter)
	if code != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	envelope := decodeV2Raw(t, stdout.String())
	metadata, _ := envelope["observation_metadata"].([]any)
	item, _ := metadata[0].(map[string]any)
	binding, _ := item["source_binding"].(map[string]any)
	if binding["status"] != "unknown" {
		t.Fatalf("source_binding=%v", binding)
	}
	if reference, exists := binding["reference"]; exists {
		t.Fatalf("unknown binding carries reference %v", reference)
	}
}

func TestExecuteJSONV2_LegacyCacheRecordKeepsWindowMetadataUnknown(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests, _ := sourceBindingCodexAdapter(t, now, "synthetic-secret")
	binding, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	legacy := providerObservation(now, "codex")
	if _, err := store.Put(t.Context(), binding, legacy); err != nil {
		t.Fatal(err)
	}

	code, output := sourceBindingOutput(t, adapter, now, "--cache=only")
	if code != 0 || requests.Load() != 0 {
		t.Fatalf("code=%d requests=%d stdout=%q", code, requests.Load(), output)
	}
	envelope := decodeV2Raw(t, output)
	bindingJSON, _ := envelope["observation_metadata"].([]any)[0].(map[string]any)["source_binding"].(map[string]any)
	if bindingJSON["status"] != "unknown" {
		t.Fatalf("legacy source_binding=%v stdout=%q", bindingJSON, output)
	}
	if _, exists := bindingJSON["reference"]; exists {
		t.Fatalf("legacy cache acquired source reference: %v", bindingJSON)
	}
	windows, _ := envelope["observation_metadata"].([]any)[0].(map[string]any)["windows"].(map[string]any)
	weekly, _ := windows["weekly"].(map[string]any)
	applicability, _ := weekly["applicability"].(map[string]any)
	pool, _ := weekly["pool"].(map[string]any)
	if weekly["category"] != "unknown" || applicability["kind"] != "unknown" || applicability["execution"] != "unknown" || pool["status"] != "unknown" {
		t.Fatalf("legacy window metadata=%v stdout=%q", weekly, output)
	}
	if _, exists := weekly["provider_identifier"]; exists {
		t.Fatalf("legacy record acquired provider identifier: %v", weekly)
	}
}

func TestExecuteJSONV2_CacheOffLeavesSourceBindingUnknown(t *testing.T) {
	now := fixedCLINow()
	adapter, _, requests, _ := sourceBindingCodexAdapter(t, now, "synthetic-secret")
	code, output := sourceBindingOutput(t, adapter, now, "--cache=off")
	if code != 0 || requests.Load() != 1 {
		t.Fatalf("code=%d requests=%d stdout=%q", code, requests.Load(), output)
	}
	envelope := decodeV2Raw(t, output)
	metadata, _ := envelope["observation_metadata"].([]any)
	item, _ := metadata[0].(map[string]any)
	binding, _ := item["source_binding"].(map[string]any)
	if binding["status"] != "unknown" {
		t.Fatalf("cache-off source_binding=%v", binding)
	}
	if _, exists := binding["reference"]; exists {
		t.Fatalf("cache-off binding carries reference: %v", binding)
	}
}

func TestExecuteJSONV2_TwoDefaultProfileContextsHaveDistinctSourceBindings(t *testing.T) {
	now := fixedCLINow()
	first, _, firstRequests, _ := sourceBindingCodexAdapter(t, now, "first-context-secret")
	second, _, secondRequests, _ := sourceBindingCodexAdapter(t, now, "second-context-secret")

	code, firstOutput := sourceBindingOutput(t, first, now)
	if code != 0 || firstRequests.Load() != 1 {
		t.Fatalf("first code=%d requests=%d stdout=%q", code, firstRequests.Load(), firstOutput)
	}
	code, secondOutput := sourceBindingOutput(t, second, now)
	if code != 0 || secondRequests.Load() != 1 {
		t.Fatalf("second code=%d requests=%d stdout=%q", code, secondRequests.Load(), secondOutput)
	}
	firstReference, _ := sourceBindingFacts(t, firstOutput)
	secondReference, _ := sourceBindingFacts(t, secondOutput)
	if firstReference == secondReference {
		t.Fatalf("two default-profile contexts share source binding %q", firstReference)
	}
}

func TestExecuteJSONV2_WindowFilterKeepsOnlySelectedMetadata(t *testing.T) {
	now := fixedCLINow()
	observation := providerObservation(now, "codex")
	for index := range observation.Windows {
		observation.Windows[index].Metadata = &evidence.WindowMetadata{Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}
	}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--window=weekly", "--format=json-v2"}, &stdout, &stderr, "test", now, &fixtureAdapter{observation: observation})
	if code != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	envelope := decodeV2Raw(t, stdout.String())
	metadata, _ := envelope["observation_metadata"].([]any)
	item, _ := metadata[0].(map[string]any)
	windows, _ := item["windows"].(map[string]any)
	if len(windows) != 1 {
		t.Fatalf("filtered windows=%v stdout=%q", windows, stdout.String())
	}
	if _, exists := windows["weekly"]; !exists {
		t.Fatalf("filtered windows=%v stdout=%q", windows, stdout.String())
	}
}

type restoringCodexSource struct {
	inner    nativeAdapter
	authFile string
}

func (s *restoringCodexSource) Observe(ctx context.Context, request evidence.Request) (evidence.Observation, error) {
	return s.inner.Observe(ctx, request)
}

func (s *restoringCodexSource) CacheBinding(ctx context.Context, request evidence.Request) (cache.Binding, error) {
	return s.inner.CacheBinding(ctx, request)
}

func (s *restoringCodexSource) ObserveWithBinding(ctx context.Context, request evidence.Request) (evidence.Observation, cache.Binding, bool, error) {
	backup := s.authFile + ".original"
	replaced := s.authFile + ".replaced"
	if err := os.Rename(s.authFile, backup); err != nil {
		return evidence.Observation{}, cache.Binding{}, false, err
	}
	if err := os.WriteFile(s.authFile, []byte(`{"tokens":{"access_token":"replacement-secret-during-read","account_id":"acct-test"}}`), 0o600); err != nil {
		_ = os.Rename(backup, s.authFile)
		return evidence.Observation{}, cache.Binding{}, false, err
	}
	defer func() {
		_ = os.Rename(s.authFile, replaced)
		_ = os.Rename(backup, s.authFile)
		_ = os.Remove(replaced)
	}()
	observer, ok := s.inner.(bindingObservingAdapter)
	if !ok {
		return evidence.Observation{}, cache.Binding{}, false, fmt.Errorf("inner source lacks read-time binding")
	}
	return observer.ObserveWithBinding(ctx, request)
}

func TestExecuteJSONV2_CredentialRestoredAfterReadRemainsUnknownAndUnpersisted(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests, authFile := sourceBindingCodexAdapter(t, now, "synthetic-secret")
	initial, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	adapter.codex = &restoringCodexSource{inner: adapter.codex, authFile: authFile}

	code, output := sourceBindingOutput(t, adapter, now)
	if code != 0 || requests.Load() != 1 {
		t.Fatalf("code=%d requests=%d stdout=%q", code, requests.Load(), output)
	}
	envelope := decodeV2Raw(t, output)
	binding, _ := envelope["observation_metadata"].([]any)[0].(map[string]any)["source_binding"].(map[string]any)
	if binding["status"] != "unknown" {
		t.Fatalf("restored source_binding=%v stdout=%q", binding, output)
	}
	if _, exists := binding["reference"]; exists {
		t.Fatalf("restored credential carried reference: %v", binding)
	}
	if _, err := os.Stat(store.SnapshotPath(initial)); !os.IsNotExist(err) {
		t.Fatalf("restored-credential observation persisted under initial binding: %v", err)
	}
	body, err := os.ReadFile(authFile)
	if err != nil || !strings.Contains(string(body), "synthetic-secret") {
		t.Fatalf("test did not restore initial credential content: %q/%v", body, err)
	}
}

func sourceBindingClaudeAdapter(t *testing.T, now time.Time) (runtimeAdapter, *cache.Store, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if strings.HasSuffix(r.URL.Path, "/profile") {
			fmt.Fprint(w, `{"account":{"uuid":"account-1"}}`)
			return
		}
		fmt.Fprint(w, `{"five_hour":{"utilization":0},"seven_day":{"utilization":20}}`)
	}))
	t.Cleanup(server.Close)
	directory := t.TempDir()
	authFile := filepath.Join(directory, ".credentials.json")
	if err := os.WriteFile(authFile, []byte(`{"claudeAiOauth":{"accessToken":"synthetic-claude-secret","expiresAt":1788973200000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return now }
	store := cache.New(filepath.Join(directory, "cache"), cache.Options{Now: clock})
	adapter := runtimeAdapter{
		claude:   claude.New(claude.Options{AuthFile: authFile, ProfileEndpoint: server.URL + "/profile", UsageEndpoint: server.URL + "/usage", Client: server.Client(), Timeout: time.Second, Now: clock}),
		newStore: func() (*cache.Store, error) { return store, nil },
	}
	return adapter, store, &requests
}

func readSourceBindingSidecarMap(t *testing.T, store *cache.Store, binding cache.Binding) map[string]any {
	t.Helper()
	path := filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "source-binding.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("source binding sidecar mode=%v", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	if len(value) != 6 || value["schema_version"] != "v1" || value["binding"] == "" || value["generation"] == "" || value["provider"] == "" || value["profile"] == "" || value["observed_at"] == "" {
		t.Fatalf("sidecar=%v", value)
	}
	return value
}

func TestExecuteJSONV2_ReadTimeVerificationSidecarRoundTripsForFileBackedClaude(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests := sourceBindingClaudeAdapter(t, now)
	code, live := runJSONV2Provider(t, adapter, now, "claude")
	if code != 0 || requests.Load() != 2 {
		t.Fatalf("live code=%d requests=%d stdout=%q", code, requests.Load(), live)
	}
	envelope := decodeV2Raw(t, live)
	bindingJSON, _ := envelope["observation_metadata"].([]any)[0].(map[string]any)["source_binding"].(map[string]any)
	if bindingJSON["status"] != "established" {
		t.Fatalf("live binding=%v stdout=%q", bindingJSON, live)
	}
	binding, err := adapter.claude.CacheBinding(t.Context(), evidence.Request{Provider: "claude", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	sidecar := readSourceBindingSidecarMap(t, store, binding)
	if sidecar["provider"] != "claude" || sidecar["profile"] != "default" {
		t.Fatalf("sidecar=%v", sidecar)
	}
	before := requests.Load()
	code, cached := runJSONV2Provider(t, adapter, now, "claude", "--cache=only")
	if code != 0 || requests.Load() != before {
		t.Fatalf("cache code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
	}
	cachedEnvelope := decodeV2Raw(t, cached)
	cachedBinding, _ := cachedEnvelope["observation_metadata"].([]any)[0].(map[string]any)["source_binding"].(map[string]any)
	if cachedBinding["status"] != "established" || cachedBinding["reference"] != bindingJSON["reference"] {
		t.Fatalf("cached binding=%v live=%v", cachedBinding, bindingJSON)
	}
}

func TestExecuteJSONV2_LegacyFileBackedCacheHitsHaveUnknownSourceBinding(t *testing.T) {
	now := fixedCLINow()
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) {
			var adapter runtimeAdapter
			var requests *atomic.Int32
			var store *cache.Store
			if provider == "codex" {
				var codexRequests *atomic.Int32
				adapter, store, codexRequests, _ = sourceBindingCodexAdapter(t, now, "synthetic-secret")
				requests = codexRequests
			} else {
				adapter, store, requests = sourceBindingClaudeAdapter(t, now)
			}
			run := func(extra ...string) (int, string) {
				if provider == "codex" {
					return sourceBindingOutput(t, adapter, now, extra...)
				}
				return runJSONV2Provider(t, adapter, now, provider, extra...)
			}
			code, live := run()
			if code != 0 {
				t.Fatalf("seed code=%d stdout=%q", code, live)
			}
			var binding cache.Binding
			var err error
			if provider == "codex" {
				binding, err = adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
			} else {
				binding, err = adapter.claude.CacheBinding(t.Context(), evidence.Request{Provider: "claude", Profile: "default"})
			}
			if err != nil {
				t.Fatal(err)
			}
			cacheDir := filepath.Dir(store.SnapshotPath(binding))
			if err := os.Remove(filepath.Join(cacheDir, "source-binding.json")); err != nil {
				t.Fatal(err)
			}
			if provider == "claude" {
				// Claude has no window metadata sidecar; Codex deliberately retains
				// its valid metadata sidecar to prove it cannot substitute for
				// read-time source verification.
				_ = os.Remove(filepath.Join(cacheDir, "window-metadata.json"))
			}
			before := requests.Load()
			code, cached := run("--cache=only")
			if code != 0 || requests.Load() != before {
				t.Fatalf("cache code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
			}
			envelope := decodeV2Raw(t, cached)
			bindingJSON, _ := envelope["observation_metadata"].([]any)[0].(map[string]any)["source_binding"].(map[string]any)
			if bindingJSON["status"] != "unknown" {
				t.Fatalf("legacy cache binding=%v stdout=%q", bindingJSON, cached)
			}
			if _, exists := bindingJSON["reference"]; exists {
				t.Fatalf("legacy cache carried reference: %v", bindingJSON)
			}
		})
	}
}

func TestExecuteJSONV2_InvalidVerificationSidecarDowngradesCacheHitOnly(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(map[string]any) []byte
	}{
		{"corrupt", func(map[string]any) []byte { return []byte(`{"schema_version":`) }},
		{"unknown member", func(value map[string]any) []byte { value["extra"] = true; data, _ := json.Marshal(value); return data }},
		{"binding mismatch", func(value map[string]any) []byte {
			value["binding"] = "wrong"
			data, _ := json.Marshal(value)
			return data
		}},
		{"generation stale", func(value map[string]any) []byte {
			value["generation"] = "00000000000000000000000000000000"
			data, _ := json.Marshal(value)
			return data
		}},
		{"observed_at mismatch", func(value map[string]any) []byte {
			value["observed_at"] = "2026-09-09T16:00:01Z"
			data, _ := json.Marshal(value)
			return data
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := fixedCLINow()
			adapter, store, requests, _ := sourceBindingCodexAdapter(t, now, "synthetic-secret")
			code, live := sourceBindingOutput(t, adapter, now)
			if code != 0 {
				t.Fatalf("seed code=%d stdout=%q", code, live)
			}
			binding, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
			if err != nil {
				t.Fatal(err)
			}
			value := readSourceBindingSidecarMap(t, store, binding)
			path := filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "source-binding.json")
			if err := os.WriteFile(path, test.mutate(value), 0o600); err != nil {
				t.Fatal(err)
			}
			before := requests.Load()
			code, cached := sourceBindingOutput(t, adapter, now, "--cache=only")
			if code != 0 || requests.Load() != before {
				t.Fatalf("cache code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
			}
			envelope := decodeV2Raw(t, cached)
			bindingJSON, _ := envelope["observation_metadata"].([]any)[0].(map[string]any)["source_binding"].(map[string]any)
			if bindingJSON["status"] != "unknown" {
				t.Fatalf("binding=%v stdout=%q", bindingJSON, cached)
			}
		})
	}
}

func rewriteWindowSidecarForCLI(t *testing.T, path string, mutate func(map[string]any)) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	mutate(value)
	data, err = json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func metadataWindowsAllUnknown(t *testing.T, output string) map[string]any {
	t.Helper()
	envelope := decodeV2Raw(t, output)
	windows, _ := envelope["observation_metadata"].([]any)[0].(map[string]any)["windows"].(map[string]any)
	for id, raw := range windows {
		window, _ := raw.(map[string]any)
		applicability, _ := window["applicability"].(map[string]any)
		pool, _ := window["pool"].(map[string]any)
		if window["category"] != "unknown" || applicability["kind"] != "unknown" || pool["status"] != "unknown" {
			t.Fatalf("window %s metadata=%v stdout=%q", id, window, output)
		}
		if strings.Contains(fmt.Sprint(window), "rate_limit") || strings.Contains(fmt.Sprint(window), "credits_config") {
			t.Fatalf("contradictory provenance rendered for %s: %v", id, window)
		}
	}
	return windows
}

func TestExecuteJSONV2_ForgedCodexWindowSourceRejectsWholeMetadataSidecar(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests, _ := sourceBindingCodexAdapter(t, now, "synthetic-secret")
	code, live := sourceBindingOutput(t, adapter, now)
	if code != 0 {
		t.Fatalf("seed code=%d stdout=%q", code, live)
	}
	binding, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "window-metadata.json")
	rewriteWindowSidecarForCLI(t, path, func(sidecar map[string]any) {
		for _, raw := range sidecar["windows"].([]any) {
			window := raw.(map[string]any)
			if window["id"] == "model_gpt-test_window_3600" {
				window["source_identifiers"] = []any{"code_review_rate_limit.primary_window"}
				window["applicability"] = map[string]any{"kind": "unknown"}
			}
		}
	})
	before := requests.Load()
	code, cached := sourceBindingOutput(t, adapter, now, "--cache=only")
	if code != 0 || requests.Load() != before {
		t.Fatalf("cache code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
	}
	metadataWindowsAllUnknown(t, cached)
}

func TestExecuteJSONV2_ForgedCodexProviderIdentifierConflictRejectsWholeMetadataSidecar(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests, _ := sourceBindingCodexAdapter(t, now, "synthetic-secret")
	code, live := sourceBindingOutput(t, adapter, now)
	if code != 0 {
		t.Fatalf("seed code=%d stdout=%q", code, live)
	}
	binding, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "window-metadata.json")
	rewriteWindowSidecarForCLI(t, path, func(sidecar map[string]any) {
		for _, raw := range sidecar["windows"].([]any) {
			window := raw.(map[string]any)
			if window["id"] == "model_gpt-test_window_3600" {
				window["provider_identifiers"] = []any{map[string]any{"field": "metered_feature", "value": "other-model"}, map[string]any{"field": "limit_name", "value": "Test model"}}
			}
		}
	})
	before := requests.Load()
	code, cached := sourceBindingOutput(t, adapter, now, "--cache=only")
	if code != 0 || requests.Load() != before {
		t.Fatalf("cache code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
	}
	metadataWindowsAllUnknown(t, cached)
}

func TestExecuteJSONV2_ForgedGrokMissingRawProductKindRejectsWholeMetadataSidecar(t *testing.T) {
	now := fixedCLINow()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := cache.Binding{Provider: "grok", Profile: "default", ResponseBoundary: "usage", SourceKind: "native_file_http", SourceName: "grok_auth", CredentialFingerprint: "synthetic", RevisionEvidence: cache.RevisionEvidenceDistinct}
	amount := evidence.JSONNumber("80")
	metadata := func(source, providerID string, applicability evidence.WindowApplicability, category evidence.WindowCategory) *evidence.WindowMetadata {
		return &evidence.WindowMetadata{SourceIdentifiers: []string{source}, ProviderIdentifier: providerID, Category: category, Applicability: applicability, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}
	}
	observation := evidence.Observation{SchemaVersion: evidence.SchemaV1, Provider: "grok", Profile: "default", Account: evidence.AccountIdentity{LastObserved: "acct", Binding: evidence.IdentityVerified}, Source: evidence.SourceIdentity{Kind: "native_file_http", Name: "grok_auth"}, ObservedAt: now, Freshness: evidence.FreshFresh, Outcome: evidence.OutcomeComplete, Windows: []evidence.Window{
		{ID: "credits", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "credits_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: metadata("GetGrokCreditsConfigResponse.credits_config.field_1", "", evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, evidence.WindowCategoryRestriction)},
		{ID: "product:api", Scope: evidence.Scope("product:api"), Unit: "percent", Limits: []evidence.Limit{{ID: "product_api_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: metadata("GetGrokCreditsConfigResponse.credits_config.field_7", "1", evidence.WindowApplicability{Kind: evidence.ApplicabilityProduct, Subject: "1"}, evidence.WindowCategoryRestriction)},
	}}
	if err := observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(t.Context(), binding, observation); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "window-metadata.json")
	validSidecar, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	source := &v2FixtureNativeSource{binding: binding, observation: evidence.Observation{}}
	adapter := runtimeAdapter{grok: source, newStore: func() (*cache.Store, error) { return store, nil }}
	assertIncomplete := func() {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := executeWithAdapterAt(t.Context(), []string{"--provider=grok", "--profile=default", "--format=json-v2", "--cache=only"}, &stdout, &stderr, "test", now, adapter)
		if code != 0 || source.calls != 0 || stderr.Len() != 0 {
			t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, source.calls, stdout.String(), stderr.String())
		}
		metadataWindowsAllUnknown(t, stdout.String())
	}
	rewriteWindowSidecarForCLI(t, path, func(sidecar map[string]any) {
		for _, raw := range sidecar["windows"].([]any) {
			window := raw.(map[string]any)
			if window["id"] == "product:api" {
				delete(window, "provider_identifier")
			}
		}
	})
	assertIncomplete()
	if err := os.WriteFile(path, validSidecar, 0o600); err != nil {
		t.Fatal(err)
	}
	rewriteWindowSidecarForCLI(t, path, func(sidecar map[string]any) {
		for _, raw := range sidecar["windows"].([]any) {
			window := raw.(map[string]any)
			if window["id"] == "product:api" {
				delete(window, "provider_identifier")
				delete(window, "source_identifiers")
			}
		}
	})
	assertIncomplete()
}

func TestExecuteJSONV2_ForgedCodexEmptySourceInvalidIdentifiersRejectWholeMetadataSidecar(t *testing.T) {
	for _, test := range []struct {
		name        string
		providerID  string
		identifiers []any
	}{
		{"conflict", "gpt-test", []any{map[string]any{"field": "metered_feature", "value": "other-model"}, map[string]any{"field": "limit_name", "value": "Test model"}}},
		{"duplicate field", "gpt-test", []any{map[string]any{"field": "metered_feature", "value": "gpt-test"}, map[string]any{"field": "metered_feature", "value": "gpt-test"}}},
		{"unknown field", "gpt-test", []any{map[string]any{"field": "model", "value": "gpt-test"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := fixedCLINow()
			adapter, store, requests, _ := sourceBindingCodexAdapter(t, now, "synthetic-secret")
			code, live := sourceBindingOutput(t, adapter, now)
			if code != 0 {
				t.Fatalf("seed code=%d stdout=%q", code, live)
			}
			binding, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(filepath.Dir(store.SnapshotPath(binding)), "window-metadata.json")
			rewriteWindowSidecarForCLI(t, path, func(sidecar map[string]any) {
				for _, raw := range sidecar["windows"].([]any) {
					window := raw.(map[string]any)
					if window["id"] == "model_gpt-test_window_3600" {
						delete(window, "source_identifiers")
						window["provider_identifier"] = test.providerID
						window["provider_identifiers"] = test.identifiers
						window["applicability"] = map[string]any{"kind": "unknown"}
					}
				}
			})
			before := requests.Load()
			code, cached := sourceBindingOutput(t, adapter, now, "--cache=only")
			if code != 0 || requests.Load() != before {
				t.Fatalf("cache code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
			}
			metadataWindowsAllUnknown(t, cached)
		})
	}
}

func TestExecuteJSONV2_ForgedGrokMissingSourceWithRawProductKindRejectsWholeMetadataSidecar(t *testing.T) {
	now := fixedCLINow()
	store := cache.New(filepath.Join(t.TempDir(), "cache"), cache.Options{Now: func() time.Time { return now }})
	binding := cache.Binding{Provider: "grok", Profile: "default", ResponseBoundary: "usage", SourceKind: "native_file_http", SourceName: "grok_auth", CredentialFingerprint: "synthetic", RevisionEvidence: cache.RevisionEvidenceDistinct}
	amount := evidence.JSONNumber("80")
	metadata := func(source, providerID string, applicability evidence.WindowApplicability, category evidence.WindowCategory) *evidence.WindowMetadata {
		sources := []string{}
		if source != "" {
			sources = []string{source}
		}
		return &evidence.WindowMetadata{SourceIdentifiers: sources, ProviderIdentifier: providerID, Category: category, Applicability: applicability, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}
	}
	observation := evidence.Observation{SchemaVersion: evidence.SchemaV1, Provider: "grok", Profile: "default", Account: evidence.AccountIdentity{LastObserved: "acct", Binding: evidence.IdentityVerified}, Source: evidence.SourceIdentity{Kind: "native_file_http", Name: "grok_auth"}, ObservedAt: now, Freshness: evidence.FreshFresh, Outcome: evidence.OutcomeComplete, Windows: []evidence.Window{
		{ID: "credits", Scope: evidence.ScopeAccount, Unit: "percent", Limits: []evidence.Limit{{ID: "credits_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: metadata("GetGrokCreditsConfigResponse.credits_config.field_1", "", evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, evidence.WindowCategoryRestriction)},
		{ID: "product:api", Scope: evidence.Scope("product:api"), Unit: "percent", Limits: []evidence.Limit{{ID: "product_api_remaining", Field: evidence.FieldRemaining, Value: evidence.Value{State: evidence.ValueDefined, Amount: &amount}}}, Metadata: metadata("", "1", evidence.WindowApplicability{Kind: evidence.ApplicabilityProduct, Subject: "1"}, evidence.WindowCategoryRestriction)},
	}}
	if err := observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(t.Context(), binding, observation); err != nil {
		t.Fatal(err)
	}
	source := &v2FixtureNativeSource{binding: binding, observation: evidence.Observation{}}
	adapter := runtimeAdapter{grok: source, newStore: func() (*cache.Store, error) { return store, nil }}
	var stdout, stderr bytes.Buffer
	code := executeWithAdapterAt(t.Context(), []string{"--provider=grok", "--profile=default", "--format=json-v2", "--cache=only"}, &stdout, &stderr, "test", now, adapter)
	if code != 0 || source.calls != 0 || stderr.Len() != 0 {
		t.Fatalf("code=%d calls=%d stdout=%q stderr=%q", code, source.calls, stdout.String(), stderr.String())
	}
	metadataWindowsAllUnknown(t, stdout.String())
}

func TestMetadataForWindowSuppressesContradictoryProvenance(t *testing.T) {
	for _, test := range []struct {
		name     string
		provider evidence.Provider
		id       evidence.WindowID
		metadata *evidence.WindowMetadata
	}{
		{"codex forged source", "codex", "model_gpt-test_window_3600", &evidence.WindowMetadata{SourceIdentifiers: []string{"code_review_rate_limit.primary_window"}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{"codex identifier conflict", "codex", "model_gpt-test_window_3600", &evidence.WindowMetadata{SourceIdentifiers: []string{"additional_rate_limits[0].rate_limit.primary_window"}, ProviderIdentifier: "gpt-test", ProviderIdentifiers: []evidence.ProviderIdentifier{{Field: "metered_feature", Value: "other-model"}, {Field: "limit_name", Value: "gpt-test"}}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{"codex empty source identifier conflict", "codex", "model_gpt-test_window_3600", &evidence.WindowMetadata{ProviderIdentifier: "gpt-test", ProviderIdentifiers: []evidence.ProviderIdentifier{{Field: "metered_feature", Value: "other-model"}, {Field: "limit_name", Value: "Test model"}}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{"codex empty source duplicate identifier field", "codex", "model_gpt-test_window_3600", &evidence.WindowMetadata{ProviderIdentifier: "gpt-test", ProviderIdentifiers: []evidence.ProviderIdentifier{{Field: "metered_feature", Value: "gpt-test"}, {Field: "metered_feature", Value: "gpt-test"}}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{"codex empty source unknown identifier field", "codex", "model_gpt-test_window_3600", &evidence.WindowMetadata{ProviderIdentifier: "gpt-test", ProviderIdentifiers: []evidence.ProviderIdentifier{{Field: "model", Value: "gpt-test"}}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityUnknown}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{"grok raw kind", "grok", "product:api", &evidence.WindowMetadata{SourceIdentifiers: []string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, ProviderIdentifier: "99", Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityProduct, Subject: "1"}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{"grok missing source with raw kind", "grok", "product:api", &evidence.WindowMetadata{ProviderIdentifier: "1", Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityProduct, Subject: "1"}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{"grok missing raw kind", "grok", "product:api", &evidence.WindowMetadata{SourceIdentifiers: []string{"GetGrokCreditsConfigResponse.credits_config.field_7"}, Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityProduct, Subject: "1"}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
		{"grok missing source and raw kind", "grok", "product:api", &evidence.WindowMetadata{Category: evidence.WindowCategoryRestriction, Applicability: evidence.WindowApplicability{Kind: evidence.ApplicabilityProduct, Subject: "1"}, Pool: evidence.WindowPool{Status: evidence.PoolStatusUnknown}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := metadataForWindow(test.provider, evidence.Window{ID: test.id, Metadata: test.metadata})
			if len(result.SourceIdentifiers) != 0 || result.ProviderIdentifier != "" || len(result.ProviderIdentifiers) != 0 {
				t.Fatalf("contradictory provenance rendered: %+v", result)
			}
			if result.Category != evidence.WindowCategoryUnknown || result.Applicability.Kind != evidence.ApplicabilityUnknown || result.Pool.Status != evidence.PoolStatusUnknown {
				t.Fatalf("contradictory metadata rendered: %+v", result)
			}
		})
	}
}
