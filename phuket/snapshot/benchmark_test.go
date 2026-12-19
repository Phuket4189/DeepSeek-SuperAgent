package snapshot

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Optional, local, disk-intensive rehearsal, never part of the quick suite.
// Two private content stores can consume 4 GiB plus the source file. Use a
// temporary volume with adequate headroom and no user data as input.
func TestTwoGiB(t *testing.T) {
	if os.Getenv("PHUKET_RUN_2GIB") != "1" {
		t.Skip("enable only for the isolated large-file exercise")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "fixture.asset")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	n := int64(2) << 30
	if err = f.Truncate(n); err != nil {
		t.Fatal(err)
	}
	// Distinct block IDs avoid a misleading all-zero deduplication result.
	for offset := int64(0); offset < n; offset += BlockSize {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], uint64(offset+1))
		if _, err = f.WriteAt(b[:], offset); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	scope := NewScope()
	origin, peer := storage(t, scope), storage(t, scope)
	options := Options{Assets: []string{"fixture.asset"}, Required: []string{"fixture.asset"}}
	stats := map[string]any{"bytes": n, "block_bytes": BlockSize, "physical_hosts": 1, "content": "sparse source, unique 4 MiB blocks"}
	start := time.Now()
	initial, err := origin.CaptureTree(t.Context(), dir, options)
	if err != nil {
		t.Fatal(err)
	}
	stats["first_capture_ms"] = time.Since(start).Milliseconds()
	start = time.Now()
	first, err := Transfer(t.Context(), origin, peer, initial.Manifest.ID(), 192)
	if err != nil || first.Sent != 192 || first.Complete || first.Total != 512 {
		t.Fatal("unexpected partial transfer", err)
	}
	if _, err = peer.Verified(t.Context(), initial.Manifest.ID()); err == nil {
		t.Fatal("partial manifest visible")
	}
	second, err := Transfer(t.Context(), origin, peer, initial.Manifest.ID(), 0)
	if err != nil || !second.Complete || second.Reused != 192 || second.Sent != 320 || first.Bytes+second.Bytes != n {
		t.Fatal("resume", err)
	}
	stats["first_transfer_ms"] = time.Since(start).Milliseconds()
	stats["first_sent_bytes"] = first.Bytes + second.Bytes
	stats["resumed_blocks"] = second.Sent
	stats["verified_on_resume"] = second.Reused
	f, err = os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte{1}, n-107); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	changed, err := origin.CaptureTree(t.Context(), dir, options)
	if err != nil {
		t.Fatal(err)
	}
	stats["second_capture_ms"] = time.Since(start).Milliseconds()
	start = time.Now()
	delta, err := Transfer(t.Context(), origin, peer, changed.Manifest.ID(), 0)
	if err != nil || !delta.Complete || delta.Reused != 511 || delta.Sent != 1 || delta.Bytes != BlockSize {
		t.Fatal("incremental transfer", err)
	}
	stats["second_transfer_ms"] = time.Since(start).Milliseconds()
	stats["reused_blocks"] = delta.Reused
	stats["delta_bytes"] = delta.Bytes
	stats["verified"] = true
	output, _ := json.Marshal(stats)
	t.Logf("LARGE_FIXTURE %s", output)
}
