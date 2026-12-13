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

	logs, err := s.InstanceLogs(ctx, token)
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
	logs, err := s.InstanceLogs(ctx, token)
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

// TestServersGroupInstances checks that instances sending the same unique
// token (one server restarted) belong to one auto-added server, and that a
// pre-added server is reused rather than duplicated.
func TestServersGroupInstances(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	unique := fmt.Sprintf("u%016x", rand.Uint64())
	pre := fmt.Sprintf("p%016x", rand.Uint64())

	added, err := s.CreateServer(ctx, ServerInput{UniqueToken: pre, Name: "Pre-added"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateServer(ctx, ServerInput{UniqueToken: pre}); err != ErrConflict {
		t.Fatalf("duplicate server: err = %v, want ErrConflict", err)
	}

	data := []byte("L line\n")
	ingest := func(instance, uniq string) LogSummary {
		h := headers(instance, 0, int64(len(data)))
		h.UniqueToken = uniq
		res, err := s.Ingest(ctx, h, data)
		if err != nil {
			t.Fatal(err)
		}
		l, err := s.GetLog(ctx, res.LogID)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	a := ingest(fmt.Sprintf("test%016x", rand.Uint64()), unique)
	b := ingest(fmt.Sprintf("test%016x", rand.Uint64()), unique)
	c := ingest(fmt.Sprintf("test%016x", rand.Uint64()), pre)
	if a.ServerID != b.ServerID {
		t.Fatalf("restarted server split into servers %d and %d", a.ServerID, b.ServerID)
	}
	if c.ServerID != added.ID || c.ServerName != "Pre-added" {
		t.Fatalf("pre-added server not used: got server %d %q", c.ServerID, c.ServerName)
	}
	srv, err := s.GetServer(ctx, a.ServerID)
	if err != nil {
		t.Fatal(err)
	}
	if !srv.AutoAdded || srv.LogCount != 2 {
		t.Fatalf("auto server = %+v, want auto_added and 2 logs", srv)
	}
	if err := s.DeleteServer(ctx, added.ID); err != ErrConflict {
		t.Fatalf("deleting a server with logs: err = %v, want ErrConflict", err)
	}

	renamed, err := s.RenameLog(ctx, a.ID, "Grand final")
	if err != nil || renamed.Name != "Grand final" {
		t.Fatalf("rename: %+v %v", renamed, err)
	}
}

// TestReceiverModes checks which games each receiver mode forwards.
func TestReceiverModes(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	newReceiver := func(mode string, servers ...int64) Receiver {
		r, err := s.CreateReceiver(ctx, ReceiverInput{Name: mode, URL: "http://example.invalid", Mode: mode, ServerIDs: servers})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.DeleteReceiver(ctx, r.ID) })
		return r
	}
	newServer := func() Server {
		srv, err := s.CreateServer(ctx, ServerInput{UniqueToken: fmt.Sprintf("u%016x", rand.Uint64())})
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
	game := func(srv Server) LogSummary {
		data := []byte("L line\n")
		h := headers(fmt.Sprintf("test%016x", rand.Uint64()), 0, int64(len(data)))
		h.UniqueToken = srv.UniqueToken
		res, err := s.Ingest(ctx, h, data)
		if err != nil {
			t.Fatal(err)
		}
		l, err := s.GetLog(ctx, res.LogID)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	wants := func(r Receiver, l LogSummary) bool {
		_, _, ok, err := s.NextForwardLog(ctx, r.ID, l.InstanceToken)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	chosen, other := newServer(), newServer()
	all := newReceiver(ModeAll)
	filtered := newReceiver(ModeServers, chosen.ID)
	manual := newReceiver(ModeManual)

	g1, g2 := game(chosen), game(other)
	for _, c := range []struct {
		r    Receiver
		l    LogSummary
		want bool
	}{
		{all, g1, true}, {all, g2, true},
		{filtered, g1, true}, {filtered, g2, false},
		{manual, g1, false}, {manual, g2, false},
	} {
		if got := wants(c.r, c.l); got != c.want {
			t.Errorf("receiver %s, game on server %d: forwarded = %v, want %v", c.r.Mode, c.l.ServerID, got, c.want)
		}
	}

	if err := s.AddLogToReceiver(ctx, manual.ID, g2.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.AddLogToReceiver(ctx, filtered.ID, g2.ID); err != nil {
		t.Fatal(err)
	}
	if !wants(manual, g2) || !wants(filtered, g2) {
		t.Error("game added by hand is not forwarded")
	}
	lr, err := s.LogReceivers(ctx, g2.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range lr {
		if x.ReceiverID == manual.ID && (!x.Manual || x.Auto) {
			t.Errorf("manual receiver status = %+v", x)
		}
	}
	if err := s.RemoveLogFromReceiver(ctx, manual.ID, g2.ID); err != nil {
		t.Fatal(err)
	}
	if wants(manual, g2) {
		t.Error("game still forwarded after removing it")
	}
	if err := s.AddLogToReceiver(ctx, manual.ID, 1<<60); err != ErrNotFound {
		t.Errorf("adding a missing game: err = %v, want ErrNotFound", err)
	}
}
