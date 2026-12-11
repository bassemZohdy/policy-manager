package bundle

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"
	"time"
)

// Data after the archive is unpacked only up to the size limit. A small
// download that unpacks to gigabytes after the last file would otherwise
// cost as much processor time as its sender likes.
func TestDataAfterTheArchiveCountsAgainstTheLimit(t *testing.T) {
	good, _, err := Build("default", []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)})
	if err != nil {
		t.Fatal(err)
	}
	gz, _ := gzip.NewReader(bytes.NewReader(good))
	archive, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	var padded bytes.Buffer
	w := gzip.NewWriter(&padded)
	w.Write(archive)
	zeros := make([]byte, 1<<20)
	for i := 0; i < 512; i++ { // 512 MiB of zeros compress to about half a megabyte
		w.Write(zeros)
	}
	w.Close()

	start := time.Now()
	_, err = Load(padded.Bytes(), cel, LoadOptions{MaxBytes: 1 << 20})
	if err == nil || !strings.Contains(err.Error(), "larger than the limit") {
		t.Fatalf("want the bundle refused as too large, got %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("refusing took %s: the padding was unpacked", took)
	}
	// A little padding is not an error: the archive is what counts.
	padded.Reset()
	w = gzip.NewWriter(&padded)
	w.Write(archive)
	w.Write(make([]byte, 1024))
	w.Close()
	if _, err := Load(padded.Bytes(), cel, LoadOptions{}); err != nil {
		t.Errorf("a padded archive within the limit: %v", err)
	}
}

// ADR-022: the sequence is part of the bytes, so of the hash and of what a
// signature covers. A bundle without one is written exactly as before.
func TestSequence(t *testing.T) {
	policies := []map[string]any{example(t, "guardrail-agent-tool.yaml", 1)}
	plain, plainHash, _ := Build("default", policies)
	zero, zeroHash, err := BuildSequenced("default", 0, policies)
	if err != nil || zeroHash != plainHash || !bytes.Equal(plain, zero) {
		t.Fatalf("sequence 0 is no sequence: %v", err)
	}
	if l, err := Load(plain, cel, LoadOptions{}); err != nil || l.Sequence != 0 || l.Manifest.SchemaVersion != SchemaVersion {
		t.Fatalf("a bundle without a sequence: %v", err)
	}
	seven, sevenHash, err := BuildSequenced("default", 7, policies)
	if err != nil {
		t.Fatal(err)
	}
	eight, eightHash, _ := BuildSequenced("default", 8, policies)
	if sevenHash == plainHash || sevenHash == eightHash {
		t.Error("the sequence must change the hash")
	}
	l, err := Load(seven, cel, LoadOptions{})
	if err != nil || l.Sequence != 7 || l.Manifest.SchemaVersion != SchemaVersionSequenced {
		t.Fatalf("a sequenced bundle: %v %+v", err, l)
	}
	for raw, want := range map[*[]byte]int64{&plain: 0, &seven: 7, &eight: 8} {
		if got, err := Sequence(*raw); err != nil || got != want {
			t.Errorf("Sequence = %d %v, want %d", got, err, want)
		}
	}
	if _, _, err := BuildSequenced("default", -1, policies); err == nil {
		t.Error("a negative sequence must be refused")
	}
	if _, err := Sequence([]byte("not a bundle")); err == nil {
		t.Error("Sequence of something that is no bundle")
	}
}
