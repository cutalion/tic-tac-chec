package store

import (
	"context"
	"database/sql"
	"time"
)

type ProfileCount struct {
	Finished int `json:"finished"`
	Wins     int `json:"wins"`
}

type ProfileStats struct {
	FinishedGames     int                     `json:"finishedGames"`
	Wins              int                     `json:"wins"`
	Losses            int                     `json:"losses"`
	Draws             int                     `json:"draws"`
	WinRate           float64                 `json:"winRate"`
	AsWhite           ProfileCount            `json:"asWhite"`
	AsBlack           ProfileCount            `json:"asBlack"`
	VsHuman           ProfileCount            `json:"vsHuman"`
	VsBot             ProfileCount            `json:"vsBot"`
	VsBotByDifficulty map[string]ProfileCount `json:"vsBotByDifficulty"`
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

// Both reads select the same set of completed games from the caller's perspective.
const profileGamesSQL = `
WITH seats AS (
	SELECT id, ended_at, winner,
		CASE WHEN white_player_id = ?1 THEN 'white' ELSE 'black' END AS side,
		CASE WHEN white_player_id = ?1 THEN black_player_id ELSE white_player_id END AS opponent_id
	FROM games
	WHERE (white_player_id = ?1 OR black_player_id = ?1)
		AND status = 'finished' AND ended_at IS NOT NULL AND winner IS NOT NULL
), profile_games AS (
	SELECT seats.id, ended_at, side,
		CASE WHEN winner = side THEN 'win' WHEN winner = 'draw' THEN 'draw' ELSE 'loss' END AS result,
		CASE WHEN players.bot_id IS NULL THEN 'human' ELSE 'bot' END AS kind,
		COALESCE(bots.difficulty, '') AS difficulty, COALESCE(bots.label, '') AS label
	FROM seats JOIN players ON players.id = seats.opponent_id
	LEFT JOIN bots ON bots.id = players.bot_id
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

func (c *ProfileCount) add(finished, wins int) {
	c.Finished += finished
	c.Wins += wins
}

func readProfileStats(ctx context.Context, tx *sql.Tx, playerID string) (ProfileStats, error) {
	const query = profileGamesSQL + `
	SELECT side, kind, difficulty, COUNT(*), SUM(result = 'win'), SUM(result = 'draw')
	FROM profile_games GROUP BY side, kind, difficulty`
	rows, err := tx.QueryContext(ctx, query, playerID)
	if err != nil {
		return ProfileStats{}, err
	}
	defer rows.Close()
	stats := ProfileStats{VsBotByDifficulty: map[string]ProfileCount{"easy": {}, "medium": {}, "hard": {}}}
	for rows.Next() {
		var side, kind, difficulty string
		var finished, wins, draws int
		if err := rows.Scan(&side, &kind, &difficulty, &finished, &wins, &draws); err != nil {
			return ProfileStats{}, err
		}
		stats.FinishedGames += finished
		stats.Wins += wins
		stats.Draws += draws
		if side == "white" {
			stats.AsWhite.add(finished, wins)
		} else {
			stats.AsBlack.add(finished, wins)
		}
		if kind == "human" {
			stats.VsHuman.add(finished, wins)
		} else {
			stats.VsBot.add(finished, wins)
			tier := stats.VsBotByDifficulty[difficulty]
			tier.add(finished, wins)
			stats.VsBotByDifficulty[difficulty] = tier
		}
	}
	if err := rows.Err(); err != nil {
		return ProfileStats{}, err
	}
	stats.Losses = stats.FinishedGames - stats.Wins - stats.Draws
	if stats.FinishedGames > 0 {
		stats.WinRate = float64(stats.Wins) / float64(stats.FinishedGames)
	}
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
