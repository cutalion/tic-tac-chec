package store

import (
	"context"
	"database/sql"
	"time"
)

type ProfileCount struct {
	Finished int     `json:"finished"`
	Wins     int     `json:"wins"`
	WinRate  float64 `json:"winRate"`
}

type ProfileMatchup struct {
	ProfileCount
	AsWhite ProfileCount `json:"asWhite"`
	AsBlack ProfileCount `json:"asBlack"`
}

type ProfilePlayer struct {
	Label string `json:"label"`
	ProfileMatchup
}

type ProfileStats struct {
	FinishedGames     int                       `json:"finishedGames"`
	Wins              int                       `json:"wins"`
	Losses            int                       `json:"losses"`
	Draws             int                       `json:"draws"`
	WinRate           float64                   `json:"winRate"`
	AsWhite           ProfileCount              `json:"asWhite"`
	AsBlack           ProfileCount              `json:"asBlack"`
	VsHuman           ProfileMatchup            `json:"vsHuman"`
	VsBot             ProfileMatchup            `json:"vsBot"`
	VsBotByDifficulty map[string]ProfileMatchup `json:"vsBotByDifficulty"`
	VsPlayers         []ProfilePlayer           `json:"vsPlayers"`
}

type ProfileOpponent struct {
	Kind       string `json:"kind"`
	Difficulty string `json:"difficulty,omitempty"`
	Label      string `json:"label,omitempty"`
}

type ProfileGame struct {
	GameID   string          `json:"gameId"`
	EndedAt  time.Time       `json:"endedAt"`
	Result   string          `json:"result"`
	Side     string          `json:"side"`
	Opponent ProfileOpponent `json:"opponent"`
}

type ProfileBoundary struct {
	EndedAt time.Time
	GameID  string
}

type ProfileHistory struct {
	Items []ProfileGame
	Next  *ProfileBoundary
}

// Materialize the viewer's seats first so SQLite uses the two player indexes.
// Filtering by status in the same step can scan every finished game on the site.
const profileGamesSQL = `
WITH seats AS MATERIALIZED (
	SELECT id, ended_at, status, winner,
		CASE WHEN white_player_id = ?1 THEN 'white' ELSE 'black' END AS side,
		CASE WHEN white_player_id = ?1 THEN black_player_id ELSE white_player_id END AS opponent_id
	FROM games
	WHERE white_player_id = ?1 OR black_player_id = ?1
), finished AS (
	SELECT id, ended_at, side, opponent_id,
		CASE WHEN winner = side THEN 'win' WHEN winner = 'draw' THEN 'draw' ELSE 'loss' END AS result
	FROM seats
	WHERE status = 'finished' AND ended_at IS NOT NULL AND winner IS NOT NULL
), opponents AS (
	SELECT opponent_id, first_played,
		CASE WHEN players.bot_id IS NULL THEN 'human' ELSE 'bot' END AS kind,
		COALESCE(bots.difficulty, '') AS difficulty, COALESCE(bots.label, accounts.username) AS name
	FROM (SELECT opponent_id, MIN(ended_at) AS first_played FROM finished GROUP BY opponent_id)
	JOIN players ON players.id = opponent_id
	LEFT JOIN bots ON bots.id = players.bot_id
	LEFT JOIN accounts ON accounts.user_id = players.user_id
), guests AS (
	-- Number guests within this viewer's full record, before applying a history cursor.
	SELECT opponent_id, 'Guest ' || ROW_NUMBER() OVER (ORDER BY first_played, opponent_id) AS guest_label
	FROM opponents WHERE name IS NULL
), profile_games AS (
	SELECT id, ended_at, side, result, opponent_id, kind, difficulty, COALESCE(name, guest_label) AS label
	FROM finished JOIN opponents USING (opponent_id) LEFT JOIN guests USING (opponent_id)
)
`

// Profile reads the overall record and the first five games in the same snapshot.
func (g *GameStore) Profile(ctx context.Context, playerID string) (ProfileStats, ProfileHistory, error) {
	tx, err := g.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ProfileStats{}, ProfileHistory{}, err
	}
	defer tx.Rollback()

	stats, err := readProfileStats(ctx, tx, playerID)
	if err != nil {
		return ProfileStats{}, ProfileHistory{}, err
	}
	page, err := readProfileHistory(ctx, tx, playerID, nil, 5)
	if err != nil {
		return ProfileStats{}, ProfileHistory{}, err
	}
	return stats, page, tx.Commit()
}

func (g *GameStore) ProfileHistory(ctx context.Context, playerID string, before ProfileBoundary) (ProfileHistory, error) {
	return readProfileHistory(ctx, g.db, playerID, &before, 25)
}

func (c ProfileCount) plus(other ProfileCount) ProfileCount {
	c.Finished += other.Finished
	c.Wins += other.Wins
	if c.Finished > 0 {
		c.WinRate = float64(c.Wins) / float64(c.Finished)
	}
	return c
}

func (m ProfileMatchup) add(white, black ProfileCount) ProfileMatchup {
	m.AsWhite = m.AsWhite.plus(white)
	m.AsBlack = m.AsBlack.plus(black)
	m.ProfileCount = m.AsWhite.plus(m.AsBlack)
	return m
}

func readProfileStats(ctx context.Context, tx *sql.Tx, playerID string) (ProfileStats, error) {
	const query = profileGamesSQL + `
	SELECT kind, difficulty, label,
		SUM(side = 'white'), SUM(side = 'white' AND result = 'win'),
		SUM(side = 'black'), SUM(side = 'black' AND result = 'win'), SUM(result = 'draw')
	FROM profile_games GROUP BY opponent_id
	ORDER BY COUNT(*) DESC, label COLLATE NOCASE`
	rows, err := tx.QueryContext(ctx, query, playerID)
	if err != nil {
		return ProfileStats{}, err
	}
	defer rows.Close()
	stats := ProfileStats{
		VsBotByDifficulty: map[string]ProfileMatchup{"easy": {}, "medium": {}, "hard": {}},
		VsPlayers:         []ProfilePlayer{},
	}
	for rows.Next() {
		var kind, difficulty, label string
		var white, black ProfileCount
		var draws int
		if err := rows.Scan(&kind, &difficulty, &label,
			&white.Finished, &white.Wins, &black.Finished, &black.Wins, &draws); err != nil {
			return ProfileStats{}, err
		}
		stats.Draws += draws
		if kind == "human" {
			stats.VsHuman = stats.VsHuman.add(white, black)
			stats.VsPlayers = append(stats.VsPlayers, ProfilePlayer{
				Label: label, ProfileMatchup: ProfileMatchup{}.add(white, black),
			})
		} else {
			stats.VsBot = stats.VsBot.add(white, black)
			stats.VsBotByDifficulty[difficulty] = stats.VsBotByDifficulty[difficulty].add(white, black)
		}
	}
	if err := rows.Err(); err != nil {
		return ProfileStats{}, err
	}
	stats.AsWhite = stats.VsHuman.AsWhite.plus(stats.VsBot.AsWhite)
	stats.AsBlack = stats.VsHuman.AsBlack.plus(stats.VsBot.AsBlack)
	total := stats.AsWhite.plus(stats.AsBlack)
	stats.FinishedGames, stats.Wins, stats.WinRate = total.Finished, total.Wins, total.WinRate
	stats.Losses = stats.FinishedGames - stats.Wins - stats.Draws
	return stats, nil
}

type profileQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func readProfileHistory(ctx context.Context, db profileQueryer, playerID string, before *ProfileBoundary, limit int) (ProfileHistory, error) {
	query := profileGamesSQL + "SELECT id, ended_at, result, side, kind, difficulty, label FROM profile_games"
	args := []any{playerID}
	if before != nil {
		query += " WHERE (ended_at, id) < (?, ?)"
		args = append(args, formatTime(before.EndedAt), before.GameID)
	}
	query += " ORDER BY ended_at DESC, id DESC LIMIT ?"
	rows, err := db.QueryContext(ctx, query, append(args, limit+1)...)
	if err != nil {
		return ProfileHistory{}, err
	}
	defer rows.Close()
	page := ProfileHistory{Items: make([]ProfileGame, 0, limit)}
	for rows.Next() {
		if len(page.Items) == limit {
			last := page.Items[limit-1]
			page.Next = &ProfileBoundary{EndedAt: last.EndedAt, GameID: last.GameID}
			break
		}
		var game ProfileGame
		var endedAt string
		if err := rows.Scan(&game.GameID, &endedAt, &game.Result, &game.Side,
			&game.Opponent.Kind, &game.Opponent.Difficulty, &game.Opponent.Label); err != nil {
			return ProfileHistory{}, err
		}
		game.EndedAt, err = parseTime(endedAt)
		if err != nil {
			return ProfileHistory{}, err
		}
		page.Items = append(page.Items, game)
	}
	return page, rows.Err()
}
