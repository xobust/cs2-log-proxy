package store

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"sync"
	"testing"
	"time"

	"cs2-log-proxy/internal/cs2"
)

// openTest connects to TEST_DATABASE_URL, or skips.
// Run: docker compose up -d postgres && TEST_DATABASE_URL=postgres://cs2:cs2@localhost:5432/cs2?sslmode=disable go test ./...
func openTest(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func headers(token string, begin, end int64) cs2.ChunkHeaders {
	return cs2.ChunkHeaders{
		InstanceToken: token, GameMap: "de_dust2", BeginOffset: begin, EndOffset: end,
		Timestamp: time.Now().Format(cs2.TimestampLayout),
	}
}

func rawLog(t *testing.T, s *Store, id int64) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := s.WriteRaw(context.Background(), id, 0, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestConcurrentIngest sends every chunk of a log several times from several
// goroutines at once (like retries landing on different instances) and checks
// the stored log is exact and has no duplicated bytes.
func TestConcurrentIngest(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	token := fmt.Sprintf("test%016x", rand.Uint64())

	var source []byte
	for i := range 300 {
		source = fmt.Appendf(source, "L 12/13/2026 - 12:00:%02d.000 - line %d\n", i%60, i)
	}
	// Split into chunks.
	var bounds [][2]int64
	for pos := int64(0); pos < int64(len(source)); {
		end := min(pos+int64(200+rand.IntN(400)), int64(len(source)))
		bounds = append(bounds, [2]int64{pos, end})
		pos = end
	}

	for i, b := range bounds {
		// Retries of the current chunk, some extended into the next chunk,
		// racing each other as if handled by different instances.
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				end := b[1]
				if i+1 < len(bounds) && rand.IntN(2) == 0 {
					end = bounds[i+1][1]
				}
				for {
					_, err := s.Ingest(ctx, headers(token, b[0], end), source[b[0]:end])
					if err == nil {
						return
					}
					t.Logf("retrying after error: %v", err)
				}
			}()
		}
		wg.Wait()
	}

	logs, err := s.ServerLogs(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("got %d logs, want 1", len(logs))
	}
	got := rawLog(t, s, logs[0].ID)
	if !bytes.Equal(got, source) {
		t.Fatalf("stored %d bytes, want %d identical bytes", len(got), len(source))
	}
	if logs[0].GapBytes != 0 {
		t.Fatalf("gap bytes = %d", logs[0].GapBytes)
	}
}

// TestNewLogSameToken checks a second match on the same server becomes a
// separate log even when its first chunk restarts at offset 0.
func TestNewLogSameToken(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	token := fmt.Sprintf("test%016x", rand.Uint64())
	a := []byte("L match one line\n")
	b := []byte("L match two line\n")
	for _, data := range [][]byte{a, b} {
		if _, err := s.Ingest(ctx, headers(token, 0, int64(len(data))), data); err != nil {
			t.Fatal(err)
		}
	}
	logs, err := s.ServerLogs(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 2 {
		t.Fatalf("got %d logs, want 2", len(logs))
	}
	if !bytes.Equal(rawLog(t, s, logs[0].ID), a) || !bytes.Equal(rawLog(t, s, logs[1].ID), b) {
		t.Fatal("log contents mixed up")
	}
}

// TestCursorCompareAndSet checks a stale worker cannot move a cursor.
func TestCursorCompareAndSet(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	token := fmt.Sprintf("test%016x", rand.Uint64())
	data := []byte("L hello\n")
	res, err := s.Ingest(ctx, headers(token, 0, int64(len(data))), data)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := s.CreateReceiver(ctx, ReceiverInput{Name: "t", URL: "http://example.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.DeleteReceiver(ctx, rec.ID) })

	ok, err := s.AdvanceCursor(ctx, rec.ID, res.LogID, 0, 8)
	if err != nil || !ok {
		t.Fatalf("first advance: ok=%v err=%v", ok, err)
	}
	ok, err = s.AdvanceCursor(ctx, rec.ID, res.LogID, 0, 8)
	if err != nil || ok {
		t.Fatalf("stale advance should fail: ok=%v err=%v", ok, err)
	}
	// Later advances, including after an error was recorded.
	if err := s.RecordForwardError(ctx, rec.ID, res.LogID, 8, "boom"); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][2]int64{{8, 16}, {16, 24}} {
		ok, err = s.AdvanceCursor(ctx, rec.ID, res.LogID, step[0], step[1])
		if err != nil || !ok {
			t.Fatalf("advance %v: ok=%v err=%v", step, ok, err)
		}
	}
}
