// Package ingest holds the storage-independent rules for placing an incoming
// CS2 log chunk into a log: append, ignore as duplicate, or start a new log.
package ingest

import (
	"bytes"
	"time"
)

// ContinuationWindow is how long a log may be idle and still be continued.
const ContinuationWindow = 2 * time.Hour

// LogState is the minimal state of an existing log needed to place a chunk.
type LogState struct {
	ID           int64
	GameMap      string
	LastOffset   int64
	LastActivity time.Time
}

// Action is what to do with an incoming chunk.
type Action int

const (
	// Append stores Data at Begin in an existing log.
	Append Action = iota
	// Duplicate means every byte is already stored; just acknowledge.
	Duplicate
	// NewLog starts a new log with Data at Begin.
	NewLog
)

func (a Action) String() string {
	switch a {
	case Append:
		return "append"
	case Duplicate:
		return "duplicate"
	case NewLog:
		return "new_log"
	}
	return "unknown"
}

// Decision describes how a chunk should be stored.
type Decision struct {
	Action Action
	LogID  int64  // target log for Append and Duplicate
	Begin  int64  // offset of Data within the log
	Data   []byte // bytes to store (trimmed of any already-stored prefix)
	Gap    int64  // bytes missing before Begin when appending past the end
}

// StoredReader returns the stored bytes of a log in [from, to). It may return
// fewer bytes if part of the range is missing.
type StoredReader func(logID, from, to int64) ([]byte, error)

// Decide places a chunk starting at begin. logs must be ordered by most
// recent activity first.
//
// CS2 sends chunks one at a time and retries a failed send from the same
// begin offset, often with more data appended. So a chunk may:
//   - continue a log exactly (begin == last offset),
//   - repeat bytes already stored, possibly extending past the end (a retry
//     whose earlier attempt was stored but not acknowledged),
//   - start a new log (offsets restart, contents differ).
//
// Retries are recognised by comparing the overlapping bytes with what is
// stored, so a new log that happens to restart at offset 0 is never mistaken
// for a retry.
func Decide(now time.Time, mapName string, begin int64, data []byte, logs []LogState, read StoredReader) (Decision, error) {
	end := begin + int64(len(data))

	for _, l := range logs {
		recent := now.Sub(l.LastActivity) < ContinuationWindow
		if begin == l.LastOffset && recent && l.GameMap == mapName {
			if len(data) == 0 {
				return Decision{Action: Duplicate, LogID: l.ID, Begin: begin}, nil
			}
			return Decision{Action: Append, LogID: l.ID, Begin: begin, Data: data}, nil
		}
		if begin < l.LastOffset && len(data) > 0 {
			to := min(end, l.LastOffset)
			stored, err := read(l.ID, begin, to)
			if err != nil {
				return Decision{}, err
			}
			if int64(len(stored)) == to-begin && bytes.Equal(stored, data[:to-begin]) {
				if end > l.LastOffset {
					return Decision{
						Action: Append, LogID: l.ID, Begin: l.LastOffset,
						Data: data[l.LastOffset-begin:],
					}, nil
				}
				return Decision{Action: Duplicate, LogID: l.ID, Begin: begin}, nil
			}
		}
	}

	// Data is missing between the latest log's end and this chunk. Keep the
	// match together and record the gap rather than splitting the log.
	if len(logs) > 0 && len(data) > 0 {
		l := logs[0]
		if begin > l.LastOffset && now.Sub(l.LastActivity) < ContinuationWindow && l.GameMap == mapName {
			return Decision{Action: Append, LogID: l.ID, Begin: begin, Data: data, Gap: begin - l.LastOffset}, nil
		}
	}

	return Decision{Action: NewLog, Begin: begin, Data: data}, nil
}
