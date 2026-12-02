package cli

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/douglasjarquin/remainder/internal/evidence"
)

func preCtimeFingerprintForUpgradeFixture(path string, info os.FileInfo) string {
	value := fmt.Sprintf("%s\x00%d\x00%d", filepath.Clean(path), info.Size(), info.ModTime().UnixNano())
	value += fmt.Sprintf("\x00%d", info.Mode())
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		value += fmt.Sprintf("\x00%d\x00%d", stat.Dev, stat.Ino)
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func TestExecuteJSONV2_PreCtimeCacheNamespaceStartsColdAndRefreshes(t *testing.T) {
	now := fixedCLINow()
	adapter, store, requests, authFile := sourceBindingCodexAdapter(t, now, "synthetic-secret")
	request := evidence.Request{Provider: "codex", Profile: "default"}
	current, err := adapter.codex.CacheBinding(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(authFile)
	if err != nil {
		t.Fatal(err)
	}
	legacy := current
	legacy.CredentialFingerprint = preCtimeFingerprintForUpgradeFixture(authFile, info)
	if legacy.CredentialFingerprint == current.CredentialFingerprint || store.SnapshotPath(legacy) == store.SnapshotPath(current) {
		t.Fatal("pre-ctime and current fingerprints did not diverge")
	}

	observation, err := adapter.codex.Observe(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Put(t.Context(), legacy, observation); err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Dir(store.SnapshotPath(legacy))
	for _, name := range []string{"window-metadata.json", "source-binding.json"} {
		if err := os.Remove(filepath.Join(legacyDir, name)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(store.SnapshotPath(legacy)); err != nil {
		t.Fatalf("legacy snapshot missing: %v", err)
	}

	before := requests.Load()
	var missOut, missErr bytes.Buffer
	missCode := executeWithAdapterAt(t.Context(), []string{"--provider=codex", "--profile=default", "--format=json-v2", "--cache=only"}, &missOut, &missErr, "test", now, adapter)
	if missCode != 1 || requests.Load() != before || !strings.Contains(missErr.String(), "cached quota evidence is unavailable") || strings.Contains(missOut.String(), "sbv1_") || strings.Contains(missOut.String(), `"outcome":"complete"`) {
		t.Fatalf("pre-ctime cache-only code=%d requests=%d before=%d stdout=%q stderr=%q", missCode, requests.Load(), before, missOut.String(), missErr.String())
	}

	code, refreshed := sourceBindingOutput(t, adapter, now)
	if code != 0 {
		t.Fatalf("refresh code=%d stdout=%q", code, refreshed)
	}
	reference, _ := sourceBindingFacts(t, refreshed)
	if _, err := os.Stat(store.SnapshotPath(current)); err != nil {
		t.Fatalf("current snapshot missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(store.SnapshotPath(current)), "source-binding.json")); err != nil {
		t.Fatalf("current source binding missing: %v", err)
	}

	before = requests.Load()
	code, cached := sourceBindingOutput(t, adapter, now, "--cache=only")
	if code != 0 || requests.Load() != before {
		t.Fatalf("cache-only code=%d requests=%d before=%d stdout=%q", code, requests.Load(), before, cached)
	}
	cachedReference, _ := sourceBindingFacts(t, cached)
	if cachedReference != reference {
		t.Fatalf("cache reference %q != refresh reference %q", cachedReference, reference)
	}
}
