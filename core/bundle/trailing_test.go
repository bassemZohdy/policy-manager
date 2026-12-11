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
