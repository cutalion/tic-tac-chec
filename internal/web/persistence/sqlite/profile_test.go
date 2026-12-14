package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	store "tic-tac-chec/internal/web/persistence/sqlite"

	"github.com/stretchr/testify/require"
)

func TestProfileCountsOnlyCompletedGamesForTheViewer(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	viewer, err := s.Users().Create(ctx)
	require.NoError(t, err)
	friend, err := s.Users().Create(ctx)
	require.NoError(t, err)
	bot, err := s.Bots().GetLatestByDifficulty(ctx, "easy")
	require.NoError(t, err)

	ended := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	white, black, draw := "white", "black", "draw"
	add := func(id, a, b, status string, winner *string, end *time.Time) {
		t.Helper()
		g := store.NewGame(id, "room", a, b)
		g.Status, g.State, g.Winner, g.EndedAt = status, []byte("{}"), winner, end
		require.NoError(t, s.Games().Create(ctx, g))
	}
	add("a", viewer.PlayerID, friend.PlayerID, "finished", &white, &ended)
	add("b", viewer.PlayerID, bot.PlayerID, "finished", &black, &ended)
	add("c", bot.PlayerID, viewer.PlayerID, "finished", &draw, &ended)
	add("d", viewer.PlayerID, friend.PlayerID, "finished", nil, &ended)
	add("e", viewer.PlayerID, friend.PlayerID, "finished", &black, nil)
	add("f", viewer.PlayerID, friend.PlayerID, "active", nil, nil)
	add("g", friend.PlayerID, bot.PlayerID, "finished", &black, &ended)

	stats, page, err := s.Games().Profile(ctx, viewer.PlayerID)
	require.NoError(t, err)
	win := store.ProfileCount{Finished: 1, Wins: 1, WinRate: 1}
	human := store.ProfileMatchup{ProfileCount: win, AsWhite: win}
	bots := store.ProfileMatchup{
		ProfileCount: store.ProfileCount{Finished: 2},
		AsWhite:      store.ProfileCount{Finished: 1},
		AsBlack:      store.ProfileCount{Finished: 1},
	}
	require.Equal(t, store.ProfileStats{
		FinishedGames: 3, Wins: 1, Losses: 1, Draws: 1, WinRate: 1.0 / 3,
		AsWhite: store.ProfileCount{Finished: 2, Wins: 1, WinRate: 0.5}, AsBlack: store.ProfileCount{Finished: 1},
		VsHuman: human, VsBot: bots,
		VsBotByDifficulty: map[string]store.ProfileMatchup{"easy": bots, "medium": {}, "hard": {}},
		VsPlayers:         []store.ProfilePlayer{{Label: "Guest 1", ProfileMatchup: human}},
	}, stats)
	require.Len(t, page.Items, 3)
	require.Nil(t, page.Next)
	require.Equal(t, store.ProfileGame{GameID: "c", EndedAt: ended, Side: "black", Result: "draw", Opponent: store.ProfileOpponent{Kind: "bot", Difficulty: "easy", Label: "Easy"}}, page.Items[0])
	require.Equal(t, "loss", page.Items[1].Result)
	require.Equal(t, store.ProfileOpponent{Kind: "human", Label: "Guest 1"}, page.Items[2].Opponent)
	require.Equal(t, "win", page.Items[2].Result)

	fresh, err := s.Users().Create(ctx)
	require.NoError(t, err)
	stats, page, err = s.Games().Profile(ctx, fresh.PlayerID)
	require.NoError(t, err)
	require.Zero(t, stats.WinRate)
	require.Zero(t, stats.AsWhite)
	require.Zero(t, stats.AsBlack)
	require.Zero(t, stats.VsHuman)
	require.Zero(t, stats.VsBot)
	require.Equal(t, []store.ProfilePlayer{}, stats.VsPlayers)
	require.Len(t, stats.VsBotByDifficulty, 3)
	require.NotNil(t, page.Items)
	require.Empty(t, page.Items)
	require.Nil(t, page.Next)
}

func TestProfileHistoryPagesThroughTimestampTies(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a, err := s.Users().Create(ctx)
	require.NoError(t, err)
	b, err := s.Users().Create(ctx)
	require.NoError(t, err)
	ended := time.Now().UTC().Truncate(time.Second)
	add := func(i int, at time.Time) {
		t.Helper()
		g := store.NewGame(fmt.Sprintf("g-%02d", i), "room", a.PlayerID, b.PlayerID)
		winner := "white"
		g.Winner, g.EndedAt, g.Status, g.State = &winner, &at, "finished", []byte("{}")
		require.NoError(t, s.Games().Create(ctx, g))
	}
	for i := 1; i <= 5; i++ {
		add(i, ended)
	}
	_, firstFive, err := s.Games().Profile(ctx, a.PlayerID)
	require.NoError(t, err)
	require.Len(t, firstFive.Items, 5)
	require.Nil(t, firstFive.Next)
	for i := 6; i <= 31; i++ {
		add(i, ended)
	}
	_, page, err := s.Games().Profile(ctx, a.PlayerID)
	require.NoError(t, err)
	require.Len(t, page.Items, 5)
	require.NotNil(t, page.Next)
	require.Equal(t, "g-27", page.Next.GameID)
	add(32, ended.Add(time.Second))
	older, err := s.Games().ProfileHistory(ctx, a.PlayerID, *page.Next)
	require.NoError(t, err)
	require.Len(t, older.Items, 25)
	require.NotNil(t, older.Next)
	for i, g := range older.Items {
		require.Equal(t, fmt.Sprintf("g-%02d", 26-i), g.GameID)
	}
	last, err := s.Games().ProfileHistory(ctx, a.PlayerID, *older.Next)
	require.NoError(t, err)
	require.Len(t, last.Items, 1)
	require.Equal(t, "g-01", last.Items[0].GameID)
	require.Nil(t, last.Next)
	exact, err := s.Games().ProfileHistory(ctx, a.PlayerID, store.ProfileBoundary{EndedAt: ended, GameID: "g-26"})
	require.NoError(t, err)
	require.Len(t, exact.Items, 25)
	require.Nil(t, exact.Next)
}

func TestProfileGroupsBotVersionsAndPreservesRecordedLabels(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "profile.db")
	s, err := store.NewStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })

	fixtures, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { fixtures.Close() })
	_, err = fixtures.ExecContext(ctx, `
		INSERT INTO bots (id, label, difficulty, version, model_path) VALUES ('easy-v2', 'Easy II', 'easy', 2, 'test');
		INSERT INTO players (id, bot_id) VALUES ('player-easy-v2', 'easy-v2');`)
	require.NoError(t, err)

	viewer, err := s.Users().Create(ctx)
	require.NoError(t, err)
	at := time.Now().UTC().Truncate(time.Second)
	winner := "black"
	for _, botID := range []string{"easy-v1", "easy-v2"} {
		bot, err := s.Bots().Get(ctx, botID)
		require.NoError(t, err)
		g := store.NewGame(botID, "room", bot.PlayerID, viewer.PlayerID)
		g.Winner, g.EndedAt, g.Status, g.State = &winner, &at, "finished", []byte("{}")
		require.NoError(t, s.Games().Create(ctx, g))
	}
	stats, page, err := s.Games().Profile(ctx, viewer.PlayerID)
	require.NoError(t, err)
	perfect := store.ProfileCount{Finished: 2, Wins: 2, WinRate: 1}
	require.Equal(t, store.ProfileMatchup{ProfileCount: perfect, AsBlack: perfect}, stats.VsBotByDifficulty["easy"])
	require.Equal(t, stats.VsBotByDifficulty["easy"], stats.VsBot)
	require.Empty(t, stats.VsPlayers)
	require.Len(t, page.Items, 2)
	require.Equal(t, "Easy II", page.Items[0].Opponent.Label)
	require.Equal(t, "Easy", page.Items[1].Opponent.Label)
}
