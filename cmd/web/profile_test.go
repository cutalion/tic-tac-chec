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
		require.Equal(t, map[string]string{"kind": "human"}, item.Opponent)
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
