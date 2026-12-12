package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	store "tic-tac-chec/internal/web/persistence/sqlite"
)

type profileHistoryPage struct {
	Items      []store.ProfileGame `json:"items"`
	HasMore    bool                `json:"hasMore"`
	NextCursor *string             `json:"nextCursor"`
}

func historyPage(history store.ProfileHistory) profileHistoryPage {
	page := profileHistoryPage{Items: history.Items}
	if history.Next != nil {
		key := history.Next.EndedAt.UTC().Format(time.RFC3339Nano) + "\n" + history.Next.GameID
		cursor := base64.RawURLEncoding.EncodeToString([]byte(key))
		page.NextCursor = &cursor
		page.HasMore = true
	}
	return page
}

func parseProfileCursor(s string) (store.ProfileBoundary, bool) {
	key, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return store.ProfileBoundary{}, false
	}
	timestamp, id, ok := strings.Cut(string(key), "\n")
	if !ok || id == "" {
		return store.ProfileBoundary{}, false
	}
	endedAt, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return store.ProfileBoundary{}, false
	}
	return store.ProfileBoundary{EndedAt: endedAt, GameID: id}, true
}

func (a *API) Profile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	client, err := a.authenticate(r)
	if err != nil {
		a.handleAuthError(w, err)
		return
	}

	stats, history, err := a.db.Games().Profile(r.Context(), client.PlayerID)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		CreatedAt time.Time          `json:"createdAt"`
		Summary   store.ProfileStats `json:"summary"`
		History   profileHistoryPage `json:"history"`
	}{client.CreatedAt.UTC(), stats, historyPage(history)})
}

func (a *API) ProfileHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	client, err := a.authenticate(r)
	if err != nil {
		a.handleAuthError(w, err)
		return
	}
	before, valid := parseProfileCursor(r.URL.Query().Get("cursor"))
	if !valid {
		http.Error(w, "invalid history cursor", http.StatusBadRequest)
		return
	}

	history, err := a.db.Games().ProfileHistory(r.Context(), client.PlayerID, before)
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(historyPage(history))
}
