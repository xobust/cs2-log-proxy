// Package sim simulates CS2 servers sending logs over HTTP, and verifies
// that what was stored and forwarded matches what was sent.
package sim

import (
	"fmt"
	"math/rand/v2"
	"time"

	"cs2-log-proxy/internal/cs2"
)

var (
	maps    = []string{"de_dust2", "de_mirage", "de_inferno", "de_nuke", "de_ancient", "de_anubis", "de_vertigo"}
	weapons = []string{"ak47", "m4a1_silencer", "awp", "deagle", "usp_silencer", "glock", "mp9", "famas", "galilar"}
	chat    = []string{"gg", "nice", "rush b", "eco?", "save", "one tap", "wp", "drop pls"}
	teams   = []string{"Astralis", "NaVi", "Vitality", "FaZe", "G2", "Spirit", "MOUZ", "Liquid", "Heroic", "Falcons"}
)

type player struct {
	name    string
	userID  int
	steamID int
	team    string // "CT" or "TERRORIST"
}

// Match generates a plausible CS2 log for one match, line by line.
type Match struct {
	rng       *rand.Rand
	Map       string
	TeamCT    string
	TeamT     string
	ScoreCT   int
	ScoreT    int
	State     string
	Tick      int64
	players   []player
	roundLive bool
	kills     int
	started   bool
}

// NewMatch creates a match generator with a deterministic seed.
func NewMatch(seed uint64) *Match {
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	m := &Match{rng: rng, Map: maps[rng.IntN(len(maps))], State: "warmup", Tick: 1000}
	ti := rng.Perm(len(teams))
	m.TeamCT, m.TeamT = teams[ti[0]], teams[ti[1]]
	for i := range 10 {
		side := "CT"
		if i >= 5 {
			side = "TERRORIST"
		}
		m.players = append(m.players, player{
			name: fmt.Sprintf("player%02d", i+1), userID: i + 2,
			steamID: 100000000 + rng.IntN(899999999), team: side,
		})
	}
	return m
}

func (p player) String() string {
	return fmt.Sprintf(`"%s<%d><[U:1:%d]><%s>"`, p.name, p.userID, p.steamID, p.team)
}

func line(t time.Time, msg string) string {
	return t.Format(cs2.TimestampLayout) + " - " + msg + "\n"
}

// Next returns the next log line(s) at time t.
func (m *Match) Next(t time.Time) string {
	m.Tick += int64(16 + m.rng.IntN(64))
	if !m.started {
		m.started = true
		return line(t, fmt.Sprintf(`Log file started (file "logs/%s.log") (game "csgo") (version "14070")`, t.Format("2006_01_02_150405"))) +
			line(t, fmt.Sprintf(`Loading map "%s"`, m.Map)) +
			line(t, fmt.Sprintf(`Started map "%s" (CRC "-%d")`, m.Map, m.rng.IntN(1<<31)))
	}
	if m.State == "gameover" {
		// MR12 is decided; players chat until the server changes map.
		a := m.players[m.rng.IntN(len(m.players))]
		return line(t, fmt.Sprintf(`%s say "%s"`, a, chat[m.rng.IntN(len(chat))]))
	}
	if !m.roundLive {
		m.roundLive, m.kills, m.State = true, 0, "live"
		return line(t, `World triggered "Round_Start"`)
	}
	r := m.rng.IntN(100)
	switch {
	case r < 12:
		a := m.players[m.rng.IntN(len(m.players))]
		v := m.players[m.rng.IntN(len(m.players))]
		for v.team == a.team {
			v = m.players[m.rng.IntN(len(m.players))]
		}
		hs := ""
		if m.rng.IntN(3) == 0 {
			hs = " (headshot)"
		}
		m.kills++
		out := line(t, fmt.Sprintf(`%s [%d %d %d] killed %s [%d %d %d] with "%s"%s`,
			a, m.rng.IntN(4000)-2000, m.rng.IntN(4000)-2000, m.rng.IntN(200),
			v, m.rng.IntN(4000)-2000, m.rng.IntN(4000)-2000, m.rng.IntN(200),
			weapons[m.rng.IntN(len(weapons))], hs))
		if m.kills >= 5+m.rng.IntN(4) {
			out += m.endRound(t)
		}
		return out
	case r < 70:
		a := m.players[m.rng.IntN(len(m.players))]
		v := m.players[m.rng.IntN(len(m.players))]
		return line(t, fmt.Sprintf(`%s [%d %d %d] attacked %s [%d %d %d] with "%s" (damage "%d") (damage_armor "%d") (health "%d") (armor "%d") (hitgroup "chest")`,
			a, m.rng.IntN(4000)-2000, m.rng.IntN(4000)-2000, m.rng.IntN(200),
			v, m.rng.IntN(4000)-2000, m.rng.IntN(4000)-2000, m.rng.IntN(200),
			weapons[m.rng.IntN(len(weapons))], 10+m.rng.IntN(90), m.rng.IntN(20), m.rng.IntN(100), m.rng.IntN(100)))
	case r < 90:
		a := m.players[m.rng.IntN(len(m.players))]
		return line(t, fmt.Sprintf(`%s purchased "%s"`, a, weapons[m.rng.IntN(len(weapons))]))
	default:
		a := m.players[m.rng.IntN(len(m.players))]
		return line(t, fmt.Sprintf(`%s say "%s"`, a, chat[m.rng.IntN(len(chat))]))
	}
}

func (m *Match) endRound(t time.Time) string {
	m.roundLive = false
	winner := "CT"
	if m.rng.IntN(2) == 0 {
		winner = "TERRORIST"
		m.ScoreT++
	} else {
		m.ScoreCT++
	}
	out := line(t, fmt.Sprintf(`Team "%s" triggered "SFUI_Notice_Target_Saved" (CT "%d") (T "%d")`, winner, m.ScoreCT, m.ScoreT)) +
		line(t, `World triggered "Round_End"`)
	if m.ScoreCT == 13 || m.ScoreT == 13 {
		m.State = "gameover"
		out += line(t, fmt.Sprintf(`Game Over: competitive mg_active %s score %d:%d`, m.Map, m.ScoreCT, m.ScoreT))
	}
	return out
}

// End returns the closing lines of the match.
func (m *Match) End(t time.Time) string {
	return line(t, "Log file closed")
}
