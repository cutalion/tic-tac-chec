package api

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"tic-tac-chec/internal/web/clients"
	store "tic-tac-chec/internal/web/persistence/sqlite"

	"golang.org/x/text/unicode/norm"
)

// ResumeSession prefers the account cookie, then the browser's guest token.
// A database failure must not silently replace a player's existing identity.
func (a *API) ResumeSession(w http.ResponseWriter, r *http.Request) {
	client, err := a.lookup(r, cookieToken(r), true)
	if errors.Is(err, ErrUnauthorized) {
		client, err = a.lookup(r, bearerToken(r), false)
	}
	if errors.Is(err, ErrUnauthorized) {
		a.CreateClient(w, r)
		return
	}
	if err != nil {
		a.handleAuthError(w, err)
		return
	}
	writeClient(w, client, http.StatusOK)
}

var validUsername = regexp.MustCompile(`^[a-zA-Z0-9_]{3,24}$`)

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func readCredentials(w http.ResponseWriter, r *http.Request) (credentials, bool) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
		return credentials{}, false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var c credentials
	if decoder.Decode(&c) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid sign-in details.", http.StatusBadRequest)
		return credentials{}, false
	}
	c.Username = strings.TrimSpace(c.Username)
	c.Password = norm.NFC.String(c.Password)
	if !validUsername.MatchString(c.Username) {
		http.Error(w, "Use 3–24 characters for your username. Choose A–Z, a–z, 0–9 or _.", http.StatusBadRequest)
		return credentials{}, false
	}
	if c.Password == "" || utf8.RuneCountInString(c.Password) > 128 {
		http.Error(w, "Enter a password of up to 128 characters.", http.StatusBadRequest)
		return credentials{}, false
	}
	return c, true
}

func newSession(r *http.Request) (*http.Cookie, store.Session) {
	cookie := sessionCookie(r)
	cookie.Value = rand.Text()
	return cookie, store.Session{
		TokenHash: sha256.Sum256([]byte(cookie.Value)),
		ExpiresAt: time.Now().Add(sessionLifetime),
	}
}

func (a *API) SignUp(w http.ResponseWriter, r *http.Request) {
	guest, err := a.lookup(r, bearerToken(r), false)
	if err != nil {
		a.handleAuthError(w, err)
		return
	}
	c, ok := readCredentials(w, r)
	if !ok {
		return
	}
	if utf8.RuneCountInString(c.Password) < 15 || strings.TrimSpace(c.Password) == "" {
		http.Error(w, "Use a password with at least 15 characters.", http.StatusBadRequest)
		return
	}

	if !a.beginPasswordAttempt(w, r, "") {
		return
	}
	defer func() { <-a.hashSlots }()
	account := store.Account{UserID: string(guest.ID), Username: c.Username, PasswordHash: passwordHash(c.Password)}
	cookie, session := newSession(r)
	err = a.db.Users().Register(r.Context(), account, session)
	if errors.Is(err, store.ErrAccountExists) {
		http.Error(w, "That username is taken. Try another.", http.StatusConflict)
		return
	}
	if err != nil {
		a.handleAuthError(w, err)
		return
	}
	a.sockets.revoke(sha256.Sum256([]byte(guest.ID)))
	http.SetCookie(w, cookie)
	writeClient(w, &clients.Client{Username: account.Username}, http.StatusCreated)
}

func (a *API) SignIn(w http.ResponseWriter, r *http.Request) {
	c, ok := readCredentials(w, r)
	if !ok {
		return
	}
	if !a.beginPasswordAttempt(w, r, c.Username) {
		return
	}
	defer func() { <-a.hashSlots }()
	account, err := a.db.Users().Account(r.Context(), c.Username)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.handleAuthError(w, err)
		return
	}
	if !passwordMatches(c.Password, account.PasswordHash) {
		http.Error(w, "Incorrect username or password.", http.StatusUnauthorized)
		return
	}
	cookie, session := newSession(r)
	if err := a.db.Users().CreateSession(r.Context(), account.UserID, session); err != nil {
		a.handleAuthError(w, err)
		return
	}
	http.SetCookie(w, cookie)
	writeClient(w, &clients.Client{Username: account.Username}, http.StatusOK)
}

func (a *API) SignOut(w http.ResponseWriter, r *http.Request) {
	cookie := sessionCookie(r)
	if current, err := r.Cookie(cookie.Name); err == nil {
		hash := sha256.Sum256([]byte(current.Value))
		if err := a.db.Users().DeleteSession(r.Context(), hash); err != nil {
			a.handleAuthError(w, err)
			return
		}
		a.sockets.revoke(hash)
	}
	cookie.MaxAge = -1
	http.SetCookie(w, cookie)
	w.WriteHeader(http.StatusNoContent)
}
