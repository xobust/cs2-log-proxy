package ingest

import (
	"testing"
	"time"
)

// fakeLogs is an in-memory set of logs keyed by ID, used as the StoredReader.
type fakeLogs map[int64][]byte

func (f fakeLogs) read(id, from, to int64) ([]byte, error) {
	b := f[id]
	if from >= int64(len(b)) {
		return nil, nil
	}
	return b[from:min(to, int64(len(b)))], nil
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	logs := fakeLogs{1: []byte("L line one\nL line two\n")}
	state := []LogState{{ID: 1, GameMap: "de_dust2", LastOffset: 22, LastActivity: now.Add(-time.Minute)}}

	tests := []struct {
		name      string
		mapName   string
		begin     int64
		data      string
		logs      []LogState
		action    Action
		wantBegin int64
		wantData  string
		wantGap   int64
	}{
		{name: "first chunk", mapName: "de_dust2", begin: 0, data: "L a\n", action: NewLog, wantData: "L a\n"},
		{name: "continue", mapName: "de_dust2", begin: 22, data: "L three\n", logs: state, action: Append, wantBegin: 22, wantData: "L three\n"},
		{name: "exact duplicate", mapName: "de_dust2", begin: 11, data: "L line two\n", logs: state, action: Duplicate},
		{name: "retry extends", mapName: "de_dust2", begin: 11, data: "L line two\nL three\n", logs: state, action: Append, wantBegin: 22, wantData: "L three\n"},
		{name: "new log at zero", mapName: "de_dust2", begin: 0, data: "L other\n", logs: state, action: NewLog, wantData: "L other\n"},
		{name: "map change", mapName: "de_mirage", begin: 22, data: "L x\n", logs: state, action: NewLog, wantBegin: 22, wantData: "L x\n"},
		{name: "gap", mapName: "de_dust2", begin: 30, data: "L late\n", logs: state, action: Append, wantBegin: 30, wantData: "L late\n", wantGap: 8},
		{
			name: "stale log", mapName: "de_dust2", begin: 22, data: "L x\n",
			logs:   []LogState{{ID: 1, GameMap: "de_dust2", LastOffset: 22, LastActivity: now.Add(-3 * time.Hour)}},
			action: NewLog, wantBegin: 22, wantData: "L x\n",
		},
		{name: "empty continue", mapName: "de_dust2", begin: 22, data: "", logs: state, action: Duplicate, wantBegin: 22},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := Decide(now, tt.mapName, tt.begin, []byte(tt.data), tt.logs, logs.read)
			if err != nil {
				t.Fatal(err)
			}
			if d.Action != tt.action {
				t.Fatalf("action = %v, want %v", d.Action, tt.action)
			}
			if tt.action == Duplicate {
				return
			}
			if d.Begin != tt.wantBegin || string(d.Data) != tt.wantData || d.Gap != tt.wantGap {
				t.Fatalf("got begin=%d data=%q gap=%d, want begin=%d data=%q gap=%d",
					d.Begin, d.Data, d.Gap, tt.wantBegin, tt.wantData, tt.wantGap)
			}
		})
	}
}

// TestReplay feeds a log through Decide in chunks with retries, duplicates and
// extended resends, and checks the reassembled log is byte-identical.
func TestReplay(t *testing.T) {
	now := time.Now()
	source := []byte{}
	for i := range 200 {
		source = append(source, []byte("L 12/13/2026 - 12:00:00.000 - event "+string(rune('a'+i%26))+"\n")...)
	}
	stored := fakeLogs{}
	var logs []LogState

	apply := func(begin, end int64) {
		d, err := Decide(now, "de_dust2", begin, source[begin:end], logs, stored.read)
		if err != nil {
			t.Fatal(err)
		}
		switch d.Action {
		case NewLog:
			id := int64(len(logs) + 1)
			stored[id] = append([]byte(nil), d.Data...)
			logs = append([]LogState{{ID: id, GameMap: "de_dust2", LastOffset: d.Begin + int64(len(d.Data)), LastActivity: now}}, logs...)
		case Append:
			if d.Gap != 0 {
				t.Fatalf("unexpected gap %d", d.Gap)
			}
			stored[d.LogID] = append(stored[d.LogID], d.Data...)
			for i := range logs {
				if logs[i].ID == d.LogID {
					logs[i].LastOffset = d.Begin + int64(len(d.Data))
				}
			}
		}
	}

	pos := int64(0)
	step := int64(97)
	for pos < int64(len(source)) {
		end := min(pos+step, int64(len(source)))
		apply(pos, end)
		// Lost ack: CS2 resends from the same offset with more data.
		ext := min(end+step/2, int64(len(source)))
		apply(pos, ext)
		// Plain duplicate.
		apply(pos, ext)
		pos = ext
	}

	if len(logs) != 1 {
		t.Fatalf("got %d logs, want 1", len(logs))
	}
	if string(stored[1]) != string(source) {
		t.Fatalf("reassembled log differs from source")
	}
}
