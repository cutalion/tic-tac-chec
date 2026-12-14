package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"tic-tac-chec/internal/web/app"
	"tic-tac-chec/internal/web/config"
	store "tic-tac-chec/internal/web/persistence/sqlite"

	"github.com/stretchr/testify/require"
)

func TestProfileEndpoints(t *testing.T) {
	ctx := t.Context()
	db := newTestStore(t)
	cfg, err := config.Load(ctx)
	require.NoError(t, err)
	handler := app.NewApp(ctx, db, *cfg).Router()

	get := func(path, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		require.Equal(t, status, response.Code, response.Body.String())
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		return response
	}
	for _, path := range []string{"/api/profile", "/api/profile/history?cursor=bad"} {
		get(path, "", http.StatusUnauthorized)
		get(path, "invalid-token", http.StatusUnauthorized)
	}

	viewer, err := db.Users().Create(ctx)
	require.NoError(t, err)
	opponent, err := db.Users().Create(ctx)
	require.NoError(t, err)
	outsider, err := db.Users().Create(ctx)
	require.NoError(t, err)
	get("/api/profile/history", viewer.ID, http.StatusBadRequest)
	get("/api/profile/history?cursor=not-valid", viewer.ID, http.StatusBadRequest)

	const total = 6
	for i := range total {
		game := store.NewGame(fmt.Sprintf("game-%d", i), "private-room", viewer.PlayerID, opponent.PlayerID)
		game.State = []byte("{}")
		require.NoError(t, db.Games().Create(ctx, game))
		require.NoError(t, db.Games().Finish(ctx, game.ID, "black", game.State, time.Unix(100, 0)))
	}

	type historyPage struct {
		Items []struct {
			GameID   string            `json:"gameId"`
			Side     string            `json:"side"`
			Result   string            `json:"result"`
			Opponent map[string]string `json:"opponent"`
		} `json:"items"`
		NextCursor *string `json:"nextCursor"`
		HasMore    bool    `json:"hasMore"`
	}
	var profile struct {
		CreatedAt time.Time                           `json:"createdAt"`
		Summary   struct{ FinishedGames, Losses int } `json:"summary"`
		History   historyPage                         `json:"history"`
	}
	first := get("/api/profile", viewer.ID, http.StatusOK)
	require.Equal(t, "application/json", first.Header().Get("Content-Type"))
	require.NoError(t, json.Unmarshal(first.Body.Bytes(), &profile))
	require.Equal(t, viewer.CreatedAt.Unix(), profile.CreatedAt.Unix())
	require.Equal(t, total, profile.Summary.FinishedGames)
	require.Equal(t, total, profile.Summary.Losses)
	require.Len(t, profile.History.Items, 5)
	require.True(t, profile.History.HasMore)
	require.NotNil(t, profile.History.NextCursor)
	for i, item := range profile.History.Items {
		require.Equal(t, fmt.Sprintf("game-%d", total-i-1), item.GameID)
		require.Equal(t, "white", item.Side)
		require.Equal(t, "loss", item.Result)
		require.Equal(t, map[string]string{"kind": "human", "label": "Guest 1"}, item.Opponent)
	}
	for _, private := range []string{opponent.ID, opponent.PlayerID, viewer.ID, viewer.PlayerID, "private-room"} {
		require.NotContains(t, first.Body.String(), private)
	}

	path := "/api/profile/history?cursor=" + url.QueryEscape(*profile.History.NextCursor)
	page := get(path, viewer.ID, http.StatusOK)
	var older historyPage
	require.NoError(t, json.Unmarshal(page.Body.Bytes(), &older))
	require.Len(t, older.Items, 1)
	require.Equal(t, "game-0", older.Items[0].GameID)
	require.False(t, older.HasMore)
	require.Nil(t, older.NextCursor)
	other := get(path, outsider.ID, http.StatusOK)
	require.JSONEq(t, `{"items":[],"nextCursor":null,"hasMore":false}`, other.Body.String())
}

func TestProfileWinRatesByOpponentAndSide(t *testing.T) {
	ctx := t.Context()
	db := newTestStore(t)
	cfg, err := config.Load(ctx)
	require.NoError(t, err)
	handler := app.NewApp(ctx, db, *cfg).Router()
	user := func() store.User {
		t.Helper()
		u, err := db.Users().Create(ctx)
		require.NoError(t, err)
		return u
	}
	viewer, friend, secondGuest, firstGuest := user(), user(), user(), user()
	bot := func(difficulty string) string {
		t.Helper()
		b, err := db.Bots().GetLatestByDifficulty(ctx, difficulty)
		require.NoError(t, err)
		return b.PlayerID
	}
	easy, medium, hard := bot("easy"), bot("medium"), bot("hard")
	me := viewer.PlayerID
	for i, game := range []struct{ white, black, winner string }{
		{me, friend.PlayerID, "white"}, {friend.PlayerID, me, "white"}, {friend.PlayerID, me, "draw"},
		{me, firstGuest.PlayerID, "white"}, {secondGuest.PlayerID, me, "white"}, {firstGuest.PlayerID, me, "black"},
		{me, easy, "white"}, {easy, me, "draw"}, {medium, me, "black"},
		{me, hard, "black"}, {me, hard, "draw"}, {hard, me, "black"}, {me, hard, "black"},
	} {
		g := store.NewGame(fmt.Sprintf("game-%d", i), "room", game.white, game.black)
		g.State = []byte("{}")
		require.NoError(t, db.Games().Create(ctx, g))
		require.NoError(t, db.Games().Finish(ctx, g.ID, game.winner, g.State, time.Unix(int64(i), 0)))
	}
	// Signing up keeps the same player, including games played as a guest.
	accountRequest(t, handler, "/api/signup", registration, friend.ID, nil, http.StatusCreated)
	get := func(path string) []byte {
		t.Helper()
		body := accountRequest(t, handler, path, "", viewer.ID, nil, http.StatusOK).Body.Bytes()
		for _, u := range []store.User{viewer, friend, firstGuest, secondGuest} {
			require.NotContains(t, string(body), u.ID)
			require.NotContains(t, string(body), u.PlayerID)
		}
		return body
	}
	type record struct {
		Finished, Wins int
		WinRate        float64
	}
	type matchup struct {
		record
		AsWhite, AsBlack record
	}
	type player struct {
		Label string
		matchup
	}
	var profile struct {
		Summary struct {
			FinishedGames, Wins int
			WinRate             float64
			AsWhite, AsBlack    record
			VsHuman, VsBot      matchup
			VsBotByDifficulty   map[string]matchup
			VsPlayers           []player
		}
		History struct{ NextCursor string }
	}
	require.NoError(t, json.Unmarshal(get("/api/profile"), &profile))
	s := profile.Summary
	require.Equal(t, record{13, 6, 6.0 / 13}, record{s.FinishedGames, s.Wins, s.WinRate})
	require.Equal(t, record{6, 3, 0.5}, s.AsWhite)
	require.Equal(t, record{7, 3, 3.0 / 7}, s.AsBlack)
	require.Equal(t, matchup{record{6, 3, 0.5}, record{2, 2, 1}, record{4, 1, 0.25}}, s.VsHuman)
	require.Equal(t, matchup{record{7, 3, 3.0 / 7}, record{4, 1, 0.25}, record{3, 2, 2.0 / 3}}, s.VsBot)
	require.Equal(t, map[string]matchup{
		"easy":   {record{2, 1, 0.5}, record{1, 1, 1}, record{1, 0, 0}},
		"medium": {record{1, 1, 1}, record{}, record{1, 1, 1}},
		"hard":   {record{4, 1, 0.25}, record{3, 0, 0}, record{1, 1, 1}},
	}, s.VsBotByDifficulty)
	require.Equal(t, []player{
		{"EndGame", matchup{record{3, 1, 1.0 / 3}, record{1, 1, 1}, record{2, 0, 0}}},
		{"Guest 1", matchup{record{2, 2, 1}, record{1, 1, 1}, record{1, 1, 1}}},
		{"Guest 2", matchup{record{1, 0, 0}, record{}, record{1, 0, 0}}},
	}, s.VsPlayers)

	var older struct {
		Items []struct{ Opponent struct{ Label string } }
	}
	require.NoError(t, json.Unmarshal(get("/api/profile/history?cursor="+url.QueryEscape(profile.History.NextCursor)), &older))
	var labels []string
	for _, item := range older.Items {
		labels = append(labels, item.Opponent.Label)
	}
	require.Equal(t, []string{"Easy", "Easy", "Guest 1", "Guest 2", "Guest 1", "EndGame", "EndGame", "EndGame"}, labels)
}
