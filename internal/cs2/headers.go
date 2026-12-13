// Package cs2 describes the HTTP log format CS2 sends via logaddress_add_http.
package cs2

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
)

// Header names sent by CS2 with every log POST.
const (
	HeaderGameMap       = "X-Game-Map"
	HeaderScoreCT       = "X-Game-Scorect"
	HeaderScoreT        = "X-Game-Scoret"
	HeaderGameState     = "X-Game-State"
	HeaderTeamCT        = "X-Game-Teamct"
	HeaderTeamT         = "X-Game-Teamt"
	HeaderBeginOffset   = "X-Logbytes-Beginoffset"
	HeaderEndOffset     = "X-Logbytes-Endoffset"
	HeaderServerAddr    = "X-Server-Addr"
	HeaderInstanceToken = "X-Server-Instance-Token"
	HeaderUniqueToken   = "X-Server-Unique-Token"
	HeaderSteamID       = "X-Steamid"
	HeaderTickStart     = "X-Tick-Start"
	HeaderTickEnd       = "X-Tick-End"
	HeaderTimestamp     = "X-Timestamp"
)

// TimestampLayout is the format of X-Timestamp, e.g. "01/30/2025 - 16:33:56.470".
const TimestampLayout = "01/02/2006 - 15:04:05.000"

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ValidToken reports whether a server token is safe to use as an identifier.
func ValidToken(s string) bool { return tokenPattern.MatchString(s) }

// ChunkHeaders holds the metadata CS2 sends with each log chunk.
type ChunkHeaders struct {
	GameMap       string `json:"game_map"`
	GameState     string `json:"game_state"`
	TeamCT        string `json:"team_ct"`
	TeamT         string `json:"team_t"`
	ScoreCT       int    `json:"score_ct"`
	ScoreT        int    `json:"score_t"`
	BeginOffset   int64  `json:"begin_offset"`
	EndOffset     int64  `json:"end_offset"`
	ServerAddr    string `json:"server_addr"`
	InstanceToken string `json:"instance_token"`
	UniqueToken   string `json:"unique_token"`
	SteamID       string `json:"steam_id"`
	TickStart     int64  `json:"tick_start"`
	TickEnd       int64  `json:"tick_end"`
	Timestamp     string `json:"timestamp"`
}

// ParseHeaders reads chunk metadata from request headers. The instance token
// and begin offset are required; other fields are best effort.
func ParseHeaders(h http.Header) (ChunkHeaders, error) {
	c := ChunkHeaders{
		GameMap:       h.Get(HeaderGameMap),
		GameState:     h.Get(HeaderGameState),
		TeamCT:        h.Get(HeaderTeamCT),
		TeamT:         h.Get(HeaderTeamT),
		ServerAddr:    h.Get(HeaderServerAddr),
		InstanceToken: h.Get(HeaderInstanceToken),
		UniqueToken:   h.Get(HeaderUniqueToken),
		SteamID:       h.Get(HeaderSteamID),
		Timestamp:     h.Get(HeaderTimestamp),
	}
	if !ValidToken(c.InstanceToken) {
		return c, fmt.Errorf("missing or invalid %s", HeaderInstanceToken)
	}
	var err error
	if c.BeginOffset, err = parseInt(h, HeaderBeginOffset, true); err != nil {
		return c, err
	}
	if c.EndOffset, err = parseInt(h, HeaderEndOffset, false); err != nil {
		return c, err
	}
	if c.BeginOffset < 0 || c.EndOffset < 0 {
		return c, fmt.Errorf("negative offset")
	}
	sct, _ := parseInt(h, HeaderScoreCT, false)
	st, _ := parseInt(h, HeaderScoreT, false)
	c.ScoreCT, c.ScoreT = int(sct), int(st)
	c.TickStart, _ = parseInt(h, HeaderTickStart, false)
	c.TickEnd, _ = parseInt(h, HeaderTickEnd, false)
	return c, nil
}

// Apply writes the chunk metadata to outgoing request headers.
func (c ChunkHeaders) Apply(h http.Header) {
	set := func(k, v string) {
		if v != "" {
			h.Set(k, v)
		}
	}
	set(HeaderGameMap, c.GameMap)
	set(HeaderGameState, c.GameState)
	set(HeaderTeamCT, c.TeamCT)
	set(HeaderTeamT, c.TeamT)
	set(HeaderServerAddr, c.ServerAddr)
	set(HeaderInstanceToken, c.InstanceToken)
	set(HeaderUniqueToken, c.UniqueToken)
	set(HeaderSteamID, c.SteamID)
	set(HeaderTimestamp, c.Timestamp)
	h.Set(HeaderScoreCT, strconv.Itoa(c.ScoreCT))
	h.Set(HeaderScoreT, strconv.Itoa(c.ScoreT))
	h.Set(HeaderBeginOffset, strconv.FormatInt(c.BeginOffset, 10))
	h.Set(HeaderEndOffset, strconv.FormatInt(c.EndOffset, 10))
	h.Set(HeaderTickStart, strconv.FormatInt(c.TickStart, 10))
	h.Set(HeaderTickEnd, strconv.FormatInt(c.TickEnd, 10))
}

func parseInt(h http.Header, key string, required bool) (int64, error) {
	v := h.Get(key)
	if v == "" {
		if required {
			return 0, fmt.Errorf("missing %s", key)
		}
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", key, err)
	}
	return n, nil
}
