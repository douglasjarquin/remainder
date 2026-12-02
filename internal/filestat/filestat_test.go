package filestat

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRevisionMetadataDetectsSameSizeMtimeRestoredWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(path, []byte("AAAAAAAA"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	initial := Fingerprint(path, before, "")
	after := before
	updated := initial
	for attempt := 0; updated == initial && attempt < 20; attempt++ {
		if attempt != 0 {
			time.Sleep(2 * time.Millisecond)
		}
		if err := os.WriteFile(path, []byte("BBBBBBBB"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
			t.Fatal(err)
		}
		after, err = os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		updated = Fingerprint(path, after, "")
	}
	if updated == initial || SameRevision(before, after) {
		t.Fatalf("same-size mtime-restored write was indistinguishable: before=%x after=%x", initial, updated)
	}
}
