package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/douglasjarquin/remainder/internal/cache"
	"github.com/douglasjarquin/remainder/internal/codex"
	"github.com/douglasjarquin/remainder/internal/evidence"
)

// TestPackagedBinary_JSONV2Contract_issue78 checks issue #78 against the extracted packaged executable.
// Controlled cache fixtures stand in for a live provider. A missing binary skips unless the package test requires it.
func TestPackagedBinary_JSONV2Contract_issue78(t *testing.T) {
	binary := os.Getenv("REMAINDER_PACKAGED_BINARY")
	if binary == "" {
		if os.Getenv("REMAINDER_REQUIRE_PACKAGED") == "1" {
			t.Fatal("REMAINDER_PACKAGED_BINARY is required")
		}
		t.Skip("set REMAINDER_PACKAGED_BINARY to the extracted packaged executable")
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("packaged executable: %v", err)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	codexHome := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, args ...string) (int, []byte, []byte) {
		t.Helper()
		command := exec.Command(binary, args...)
		command.Env = []string{
			"HOME=" + home,
			"CODEX_HOME=" + codexHome,
			"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
			"PATH=/usr/bin:/bin",
			"TERM=dumb",
		}
		var stdout, stderr bytes.Buffer
		command.Stdout = &stdout
		command.Stderr = &stderr
		err := command.Run()
		code := 0
		if err != nil {
			exit, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("%v: %v", args, err)
			}
			code = exit.ExitCode()
		}
		return code, stdout.Bytes(), stderr.Bytes()
	}

	code, stdout, stderr := run(t, "--version")
	if code != 0 || len(stderr) != 0 || !bytes.Contains(stdout, []byte("remainder ")) {
		t.Fatalf("version code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "--help")
	if code != 0 || len(stderr) != 0 || !bytes.Contains(stdout, []byte("json-v2")) {
		t.Fatalf("help code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".cache", "remainder")); !os.IsNotExist(err) {
		t.Fatalf("help created a cache: %v", err)
	}
	code, stdout, stderr = run(t, "--definitely-invalid")
	if code != 2 || len(stdout) != 0 || !bytes.Contains(stderr, []byte("unknown flag")) {
		t.Fatalf("invalid flag code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = run(t, "--format=json-v2", "--cache=off", "--provider=codex", "--profile=default")
	envelope := decodePackagedEnvelope(t, stdout)
	if code != 1 || envelope.Outcome != "unavailable" || len(envelope.Diagnostics) == 0 || envelope.Diagnostics[0].Category != "quota_collection_failure" {
		t.Fatalf("missing credential code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	authPath := filepath.Join(codexHome, "auth.json")
	if err := os.WriteFile(authPath, []byte(`{"tokens":{"access_token":"synthetic-secret","account_id":"acct-test"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	binding, err := codex.New(codex.Options{AuthFile: authPath}).CacheBinding(t.Context(), evidence.Request{Provider: "codex", Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := cache.NewUserStore(cache.Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	complete := cacheObservation(now)
	if _, err := store.Put(t.Context(), binding, complete); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = run(t, "--provider=codex", "--profile=default", "--format=json-v2", "--cache=only", "--max-age=1h")
	envelope = decodePackagedEnvelope(t, stdout)
	if code != 0 || len(stderr) != 0 || envelope.SchemaVersion != "v2" || envelope.Outcome != "complete" || len(envelope.Observations) != 1 || envelope.Observations[0].SchemaVersion != "v1" || len(envelope.Diagnostics) != 0 {
		t.Fatalf("complete code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "--provider=codex", "--profile=default", "--format=json", "--cache=only", "--max-age=1h")
	var v1 map[string]any
	if err := json.Unmarshal(stdout, &v1); err != nil {
		t.Fatal(err)
	}
	if code != 0 || v1["schema_version"] != "v1" || v1["diagnostics"] != nil {
		t.Fatalf("json v1 code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "value", "--provider=codex", "--profile=default", "--window=weekly", "--field=remaining", "--cache=only", "--max-age=1h")
	if code != 0 || string(stdout) != "80\n" || len(stderr) != 0 {
		t.Fatalf("value code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = run(t, "--provider=nope", "--format=json-v2", "--cache=off")
	envelope = decodePackagedEnvelope(t, stdout)
	if code != 2 || envelope.SchemaVersion != "v2" || len(envelope.Diagnostics) == 0 || envelope.Diagnostics[0].Category != "invalid_selection" {
		t.Fatalf("invalid selection code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	partial := complete
	partial.Outcome = evidence.OutcomePartial
	partial.Failures = []evidence.Failure{{Scope: "model", Message: "source field unavailable"}}
	if _, err := store.Put(t.Context(), binding, partial); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = run(t, "--provider=codex", "--profile=default", "--format=json-v2", "--cache=only", "--max-age=1h")
	envelope = decodePackagedEnvelope(t, stdout)
	if code != 3 || envelope.Outcome != "partial" || len(envelope.Observations) != 1 || len(envelope.Diagnostics) == 0 || envelope.Diagnostics[0].Category != "quota_collection_failure" {
		t.Fatalf("partial code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if err := os.WriteFile(store.SnapshotPath(binding), []byte(`{"schema_version":`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = run(t, "--provider=codex", "--profile=default", "--format=json-v2", "--cache=only", "--max-age=1h")
	envelope = decodePackagedEnvelope(t, stdout)
	if code != 1 || envelope.Outcome != "unavailable" || len(envelope.Diagnostics) == 0 || envelope.Diagnostics[0].Origin != "cache" {
		t.Fatalf("malformed cache code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func decodePackagedEnvelope(t *testing.T, stdout []byte) v2EnvelopeFixture {
	t.Helper()
	var envelope v2EnvelopeFixture
	if err := json.Unmarshal(stdout, &envelope); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	return envelope
}
