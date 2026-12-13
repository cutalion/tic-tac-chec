package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tic-tac-chec/internal/web/app"
	"tic-tac-chec/internal/web/clients"
	"tic-tac-chec/internal/web/config"
	store "tic-tac-chec/internal/web/persistence/sqlite"
	"tic-tac-chec/internal/web/room"
	"tic-tac-chec/internal/web/ws"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

const credentials = `{"username":"EndGame","password":"a quiet move on d4"}`
const registration = `{"username":"EndGame","password":"a quiet move on d4","passwordConfirmation":"a quiet move on d4"}`
const changePassword = `{"currentPassword":"a quiet move on d4","newPassword":"NextMove","passwordConfirmation":"NextMove"}`

func accountRequest(t *testing.T, handler http.Handler, path, body, guest string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
	t.Helper()
	method := http.MethodPost
	if path == "/api/me" || strings.HasPrefix(path, "/api/profile") {
		method = http.MethodGet
	}
	r := httptest.NewRequest(method, "https://game.test"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if guest != "" {
		r.Header.Set("Authorization", "Bearer "+guest)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	require.Equal(t, status, w.Code, "%s: %s", path, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	return w
}

func TestAccountRejectsCrossOriginAndNonJSON(t *testing.T) {
	router, app := setupAppServer(t)
	guest, err := app.Clients().Create(t.Context())
	require.NoError(t, err)
	for _, path := range []string{"/api/session", "/api/signup", "/api/signin", "/api/change-password", "/api/signout"} {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(credentials))
		r.Header.Set("Authorization", "Bearer "+string(guest.ID))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://unrelated.test")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, 403, w.Code)
		require.Empty(t, w.Result().Cookies())
	}
	r := httptest.NewRequest(http.MethodPost, "/api/signup", strings.NewReader(registration))
	r.Header.Set("Authorization", "Bearer "+string(guest.ID))
	r.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	require.Equal(t, 415, w.Code)
	r = httptest.NewRequest(http.MethodPost, "/api/bot-game", nil)
	r.Header.Set("Sec-Fetch-Site", "same-site")
	r.AddCookie(&http.Cookie{Name: "ttc-session", Value: "cookie"})
	w = httptest.NewRecorder()
	router.ServeHTTP(w, r)
	require.Equal(t, 403, w.Code)
}

func TestAccountThrottlesRepeatedSignInAttempts(t *testing.T) {
	router, app := setupAppServer(t)
	guest, err := app.Clients().Create(t.Context())
	require.NoError(t, err)
	cookie := accountRequest(t, router, "/api/signup", registration, string(guest.ID), nil, 201).Result().Cookies()[0]
	wrong := strings.Replace(credentials, "d4", "e4", 1)
	for range 8 {
		accountRequest(t, router, "/api/signin", wrong, "", nil, 401)
	}
	sameName := strings.Replace(credentials, "EndGame", "ENDGAME", 1)
	limited := accountRequest(t, router, "/api/signin", sameName, "", nil, 429)
	require.NotEmpty(t, limited.Header().Get("Retry-After"))
	accountRequest(t, router, "/api/change-password", changePassword, "", cookie, 429)
	accountRequest(t, router, "/api/signin", strings.Replace(credentials, "EndGame", "rook", 1), "", nil, 401)
}

func TestAccountWebSockets(t *testing.T) {
	router, app := setupAppServer(t)
	server := httptest.NewTLSServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	guest, err := app.Clients().Create(ctx)
	require.NoError(t, err)
	other, err := app.Clients().Create(ctx)
	require.NoError(t, err)
	entry := app.RoomRegistry().Create(room.Pairing{Players: [2]clients.Client{*guest, *other}})
	go entry.Room.Run()
	defer close(entry.Room.Quit)

	dial := func(path string, cookie *http.Cookie) (*websocket.Conn, *http.Response, error) {
		headers := make(http.Header)
		if cookie != nil {
			headers.Set("Cookie", cookie.Name+"="+cookie.Value)
		}
		return websocket.Dial(ctx, "wss"+strings.TrimPrefix(server.URL, "https")+path,
			&websocket.DialOptions{HTTPHeader: headers, HTTPClient: server.Client()})
	}
	old, _, err := dial("/ws/lobby?token="+string(guest.ID), nil)
	require.NoError(t, err)
	defer old.CloseNow()
	readJSON[ws.LobbyWaitMessage](t, ctx, old)
	signup := accountRequest(t, router, "/api/signup", registration, string(guest.ID), nil, 201)
	cookie := signup.Result().Cookies()[0]
	assertClosed := func(sock *websocket.Conn) {
		t.Helper()
		timeout, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, _, err := sock.Read(timeout)
		require.Error(t, err)
		require.NoError(t, timeout.Err(), "socket should be revoked immediately")
	}
	assertClosed(old)
	path := "/ws/room/" + string(entry.Room.ID)
	_, resp, err := dial(path+"?token="+string(guest.ID), nil)
	require.Error(t, err)
	require.Equal(t, 401, resp.StatusCode)
	_, resp, err = websocket.Dial(ctx, server.URL+path, &websocket.DialOptions{
		HTTPClient: server.Client(), HTTPHeader: http.Header{
			"Origin": {"https://unrelated.test"},
			"Cookie": {cookie.Name + "=" + cookie.Value},
		},
	})
	require.Error(t, err)
	require.Equal(t, 403, resp.StatusCode)
	sock, _, err := dial(path, cookie)
	require.NoError(t, err)
	defer sock.CloseNow()
	require.Equal(t, string(entry.Room.ID), string(readJSON[ws.RoomJoinedMessage](t, ctx, sock).RoomID))
	readJSON[ws.GameStateMessage](t, ctx, sock)
	otherLogin := accountRequest(t, router, "/api/signin", credentials, "", nil, 200).Result().Cookies()[0]
	replacement, _, err := dial(path, otherLogin)
	require.NoError(t, err)
	defer replacement.CloseNow()
	readJSON[ws.RoomJoinedMessage](t, ctx, replacement)
	readJSON[ws.GameStateMessage](t, ctx, replacement)
	_, _, err = sock.Read(ctx)
	require.Equal(t, ws.StatusReplaced, websocket.CloseStatus(err))
	accountRequest(t, router, "/api/signout", "", "", cookie, 204)
	require.NoError(t, replacement.Write(ctx, websocket.MessageText, []byte(`{"type":"reaction","reaction":"👋"}`)))
	require.Equal(t, "reaction", readJSON[ws.OutboundReactionMessage](t, ctx, replacement).Type)
	fresh := accountRequest(t, router, "/api/signin", credentials, "", nil, 200).Result().Cookies()[0]
	rotated := accountRequest(t, router, "/api/change-password", changePassword, "", fresh, 204).Result().Cookies()[0]
	assertClosed(replacement)
	_, resp, err = dial(path, otherLogin)
	require.Error(t, err)
	require.Equal(t, 401, resp.StatusCode)
	active, _, err := dial("/ws/lobby", rotated)
	require.NoError(t, err)
	defer active.CloseNow()
	readJSON[ws.LobbyWaitMessage](t, ctx, active)
	accountRequest(t, router, "/api/signout", "", "", rotated, 204)
	assertClosed(active)
}

func TestSecondDeviceCanTakeOverMatchmaking(t *testing.T) {
	router, app := setupAppServer(t)
	server := httptest.NewTLSServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	player, err := app.Clients().Create(ctx)
	require.NoError(t, err)
	opponent, err := app.Clients().Create(ctx)
	require.NoError(t, err)
	first := accountRequest(t, router, "/api/signup", registration, string(player.ID), nil, 201).Result().Cookies()[0]
	second := accountRequest(t, router, "/api/signin", credentials, "", nil, 200).Result().Cookies()[0]
	join := func(auth http.Header) *websocket.Conn {
		t.Helper()
		sock, _, err := websocket.Dial(ctx, server.URL+"/ws/lobby", &websocket.DialOptions{
			HTTPHeader: auth, HTTPClient: server.Client(),
		})
		require.NoError(t, err)
		t.Cleanup(func() { sock.CloseNow() })
		readJSON[ws.LobbyWaitMessage](t, ctx, sock)
		return sock
	}
	original := join(http.Header{"Cookie": {first.Name + "=" + first.Value}})
	replacement := join(http.Header{"Cookie": {second.Name + "=" + second.Value}})
	_, _, err = original.Read(ctx)
	require.Error(t, err)
	peer := join(http.Header{"Authorization": {"Bearer " + string(opponent.ID)}})
	paired := readJSON[ws.LobbyPairedMessage](t, ctx, replacement)
	require.Equal(t, paired.RoomID, readJSON[ws.LobbyPairedMessage](t, ctx, peer).RoomID)
	require.Equal(t, ws.StatusReplaced, websocket.CloseStatus(err))
}

func TestPasswordAccountKeepsGuestRecord(t *testing.T) {
	ctx := t.Context()
	db := newTestStore(t)
	cfg, err := config.Load(ctx)
	require.NoError(t, err)
	router := app.NewApp(ctx, db, *cfg).Router()
	guest, err := db.Users().Create(ctx)
	require.NoError(t, err)
	opponent, err := db.Users().Create(ctx)
	require.NoError(t, err)
	game := store.NewGame("opening", "room", guest.PlayerID, opponent.PlayerID)
	game.State = []byte("{}")
	require.NoError(t, db.Games().Create(ctx, game))
	require.NoError(t, db.Games().Finish(ctx, game.ID, "white", game.State, time.Now()))
	before := accountRequest(t, router, "/api/profile", "", guest.ID, nil, 200).Body.String()
	require.Contains(t, before, `"wins":1`)

	signup := accountRequest(t, router, "/api/signup", registration, guest.ID, nil, 201)
	const me = `{"username":"EndGame"}`
	require.JSONEq(t, me, signup.Body.String())
	require.Len(t, signup.Result().Cookies(), 1)
	first := signup.Result().Cookies()[0]
	require.Equal(t, "__Host-ttc-session", first.Name)
	require.True(t, first.HttpOnly && first.Secure)
	require.Equal(t, http.SameSiteStrictMode, first.SameSite)
	require.Equal(t, "/", first.Path)
	require.Positive(t, first.MaxAge)
	require.NotEqual(t, guest.ID, first.Value)
	require.JSONEq(t, before, accountRequest(t, router, "/api/profile", "", "", first, 200).Body.String())
	require.JSONEq(t, me, accountRequest(t, router, "/api/me", "", "", first, 200).Body.String())
	accountRequest(t, router, "/api/me", "", guest.ID, nil, 401)
	accountRequest(t, router, "/api/profile?token="+guest.ID, "", "", nil, 401)
	accountRequest(t, router, "/api/profile", "", first.Value, nil, 401)
	accountRequest(t, router, "/api/profile", "", "invalid", first, 401)
	accountRequest(t, router, "/api/signup", registration, guest.ID, nil, 401)
	accountRequest(t, router, "/api/signin", credentials, "", first, 409)
	accountRequest(t, router, "/api/signup", registration, opponent.ID, first, 409)
	saved, err := db.Users().Account(ctx, "endgame")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(saved.PasswordHash, "$argon2id$"))
	require.NotContains(t, saved.PasswordHash, "a quiet move on d4")

	// Another device can sign in even after a restart. It gets its own session.
	router = app.NewApp(ctx, db, *cfg).Router()
	login := accountRequest(t, router, "/api/signin", strings.Replace(credentials, "EndGame", "endgame", 1), "", nil, 200)
	require.JSONEq(t, me, login.Body.String())
	require.Len(t, login.Result().Cookies(), 1)
	second := login.Result().Cookies()[0]
	require.NotEqual(t, first.Value, second.Value)
	require.JSONEq(t, before, accountRequest(t, router, "/api/profile", "", "", second, 200).Body.String())

	logout := accountRequest(t, router, "/api/signout", "", "", first, 204)
	require.Len(t, logout.Result().Cookies(), 1)
	require.Negative(t, logout.Result().Cookies()[0].MaxAge)
	accountRequest(t, router, "/api/me", "", "", first, 401)
	accountRequest(t, router, "/api/profile", "", "", first, 401)
	accountRequest(t, router, "/api/me", "", "", second, 200)
	accountRequest(t, router, "/api/signout", "", "", first, 204)
	accountRequest(t, router, "/api/signin", credentials, "", nil, 200)
}

func TestBrowserSessionResumesAccountOrLocalGuest(t *testing.T) {
	router, _ := setupAppServer(t)
	var guest struct{ Token string }
	start := accountRequest(t, router, "/api/session", "", "", nil, 201)
	require.NoError(t, json.Unmarshal(start.Body.Bytes(), &guest))
	require.NotEmpty(t, guest.Token)
	resume := accountRequest(t, router, "/api/session", "", guest.Token, nil, 200)
	require.JSONEq(t, start.Body.String(), resume.Body.String())
	signup := accountRequest(t, router, "/api/signup", registration, guest.Token, nil, 201)
	cookie := signup.Result().Cookies()[0]
	resume = accountRequest(t, router, "/api/session", "", guest.Token, cookie, 200)
	require.JSONEq(t, `{"username":"EndGame"}`, resume.Body.String())
	accountRequest(t, router, "/api/signout", "", "", cookie, 204)
	replacement := accountRequest(t, router, "/api/session", "", guest.Token, cookie, 201)
	require.NotContains(t, replacement.Body.String(), guest.Token)
}

func TestAccountCredentials(t *testing.T) {
	router, app := setupAppServer(t)
	guest, err := app.Clients().Create(t.Context())
	require.NoError(t, err)
	id := string(guest.ID)
	accountRequest(t, router, "/api/signup", registration, "", nil, 401)
	accountRequest(t, router, "/api/signup", registration, "missing", nil, 401)
	for _, name := range []string{"ab", "!bc", "too many spaces", "_Alice", "Bob_", "___", strings.Repeat("a", 25)} {
		accountRequest(t, router, "/api/signup", strings.Replace(registration, "EndGame", name, 1), id, nil, 400)
		accountRequest(t, router, "/api/signin", strings.Replace(credentials, "EndGame", name, 1), "", nil, 400)
	}
	for _, invalid := range []string{
		"not json", "{}", registration + "{}", strings.Repeat(" ", 9000) + registration,
		credentials, strings.Replace(registration, "d4", "e4", 1),
		strings.ReplaceAll(registration, "a quiet move on d4", "        "),
		strings.Replace(registration, "}", `,"userId":"other"}`, 1),
	} {
		accountRequest(t, router, "/api/signup", invalid, id, nil, 400)
	}
	accountRequest(t, router, "/api/signin", strings.Replace(credentials, "a quiet move on d4", "1234567", 1), "", nil, 400)
	accountRequest(t, router, "/api/signup", registration, id, nil, 201)
	other, err := app.Clients().Create(t.Context())
	require.NoError(t, err)
	duplicate := strings.Replace(registration, "EndGame", "endGame", 1)
	accountRequest(t, router, "/api/signup", duplicate, string(other.ID), nil, 409)
	accountRequest(t, router, "/api/me", "", string(other.ID), nil, 200)
	wrong := accountRequest(t, router, "/api/signin", strings.Replace(credentials, "d4", "b1", 1), "", nil, 401)
	missing := accountRequest(t, router, "/api/signin", strings.Replace(credentials, "EndGame", "Unknown", 1), "", nil, 401)
	require.Equal(t, missing.Body.String(), wrong.Body.String())
	require.Empty(t, wrong.Result().Cookies())
	require.Empty(t, missing.Result().Cookies())
}

func TestAccountPassphraseThroughHTTPSProxy(t *testing.T) {
	router, app := setupAppServer(t)
	guest, err := app.Clients().Create(t.Context())
	require.NoError(t, err)
	for _, size := range []int{7, 129} {
		body := strings.ReplaceAll(registration, "a quiet move on d4", strings.Repeat("♞", size))
		accountRequest(t, router, "/api/signup", body, string(guest.ID), nil, 400)
	}
	body := `{"username":"1_2","password":"` + strings.Repeat("é", 8) + `","passwordConfirmation":"` + strings.Repeat("e\u0301", 8) + `"}`
	accountRequest(t, router, "/api/signup", body, string(guest.ID), nil, 201)

	// Caddy forwards HTTPS requests over HTTP. A different keyboard may also
	// send the same passphrase as separate letters and combining accents.
	login := `{"username":"1_2","password":"` + strings.Repeat("e\u0301", 8) + `"}`
	r := httptest.NewRequest(http.MethodPost, "/api/signin", strings.NewReader(login))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	require.Equal(t, 200, w.Code)
	cookies := w.Result().Cookies()
	require.Len(t, cookies, 1)
	require.Equal(t, "__Host-ttc-session", cookies[0].Name)
	require.True(t, cookies[0].Secure)
}

func TestChangePassword(t *testing.T) {
	router, app := setupAppServer(t)
	guest, err := app.Clients().Create(t.Context())
	require.NoError(t, err)
	const path = "/api/change-password"
	accountRequest(t, router, path, changePassword, "", nil, 401)
	accountRequest(t, router, path, changePassword, string(guest.ID), nil, 401)
	first := accountRequest(t, router, "/api/signup", registration, string(guest.ID), nil, 201).Result().Cookies()[0]
	before := accountRequest(t, router, "/api/profile", "", "", first, 200).Body.String()
	second := accountRequest(t, router, "/api/signin", credentials, "", nil, 200).Result().Cookies()[0]
	accountRequest(t, router, path, changePassword, "invalid", first, 401)
	for _, invalid := range []string{
		"not json", changePassword + "{}",
		`{"currentPassword":"a quiet move on d4","newPassword":"NextMove"}`,
		`{"newPassword":"NextMove","passwordConfirmation":"NextMove"}`,
		strings.Replace(changePassword, "NextMove", "OtherMove", 1),
		strings.ReplaceAll(changePassword, "NextMove", "1234567"),
		strings.ReplaceAll(changePassword, "NextMove", "        "),
		strings.ReplaceAll(changePassword, "NextMove", strings.Repeat("a", 129)),
		strings.Replace(changePassword, "}", `,"username":"other"}`, 1),
	} {
		accountRequest(t, router, path, invalid, "", first, 400)
	}
	wrong := strings.Replace(changePassword, "d4", "e4", 1)
	accountRequest(t, router, path, wrong, "", first, 403)
	accountRequest(t, router, "/api/me", "", "", second, 200)

	changed := accountRequest(t, router, path, changePassword, "", first, 204)
	require.Len(t, changed.Result().Cookies(), 1)
	fresh := changed.Result().Cookies()[0]
	require.NotEqual(t, first.Value, fresh.Value)
	require.True(t, fresh.HttpOnly && fresh.Secure)
	require.JSONEq(t, before, accountRequest(t, router, "/api/profile", "", "", fresh, 200).Body.String())
	accountRequest(t, router, "/api/me", "", "", first, 401)
	accountRequest(t, router, "/api/me", "", "", second, 401)
	accountRequest(t, router, path, changePassword, "", second, 401)
	accountRequest(t, router, "/api/signin", credentials, "", nil, 401)
	login := strings.Replace(credentials, "a quiet move on d4", "NextMove", 1)
	accountRequest(t, router, "/api/signin", login, "", nil, 200)
}

func TestAccountMaximumLengths(t *testing.T) {
	router, app := setupAppServer(t)
	guest, err := app.Clients().Create(t.Context())
	require.NoError(t, err)
	name := "9" + strings.Repeat("_", 22) + "Z"
	// A JSON client may send each non-BMP character as two UTF-16 escapes.
	current := strings.Repeat(`\ud83d\udc31`, 128)
	next := strings.Repeat(`\ud83d\udc36`, 128)
	signup := strings.Replace(registration, "EndGame", name, 1)
	signup = strings.ReplaceAll(signup, "a quiet move on d4", current)
	cookie := accountRequest(t, router, "/api/signup", signup, string(guest.ID), nil, 201).Result().Cookies()[0]
	body := strings.Replace(changePassword, "a quiet move on d4", current, 1)
	body = strings.ReplaceAll(body, "NextMove", next)
	accountRequest(t, router, "/api/change-password", body, "", cookie, 204)
	login := strings.Replace(credentials, "EndGame", name, 1)
	login = strings.Replace(login, "a quiet move on d4", strings.Repeat("🐶", 128), 1)
	accountRequest(t, router, "/api/signin", login, "", nil, 200)
}
