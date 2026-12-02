package cli

import (
	"bytes"
	"context"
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
	"github.com/douglasjarquin/remainder/internal/codex"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

func sourceBindingCodexAdapter(t *testing.T, now time.Time, token string) (runtimeAdapter, *cache.Store, *atomic.Int32, string) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"account_id":"acct-test","rate_limit":{"primary_window":{"used_percent":1,"limit_window_seconds":18000},"secondary_window":{"used_percent":2,"limit_window_seconds":604800}},"additional_rate_limits":[{"metered_feature":"gpt-test","limit_name":"Test model","rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":3600}}}]}`))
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

	if err := os.WriteFile(authFile, []byte(`{"tokens":{"access_token":"synthetic-secret-replaced","account_id":"acct-test"}}`), 0o600); err != nil {
		t.Fatal(err)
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
	reference, windows := sourceBindingFacts(t, output)
	if reference == "" {
		t.Fatalf("missing source reference: %q", output)
	}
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
	current, err := adapter.codex.CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if current != initial {
		t.Fatalf("test did not restore initial credential revision")
	}
}
