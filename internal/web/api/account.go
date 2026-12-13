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

var validUsername = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_]{1,22}[a-zA-Z0-9]$`)

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func readAccountJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
		return false
	}
	// Three 128-character passwords can exceed 4 KiB with JSON surrogate pairs.
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dst) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid account details.", http.StatusBadRequest)
		return false
	}
	return true
}

func (c *credentials) validate(w http.ResponseWriter) bool {
	c.Username = strings.TrimSpace(c.Username)
	c.Password = norm.NFC.String(c.Password)
	if !validUsername.MatchString(c.Username) {
		http.Error(w, "Use 3–24 letters (A–Z), digits or underscores. Start and end with a letter or digit.", http.StatusBadRequest)
		return false
	}
	return validPassword(w, c.Password)
}

func validPassword(w http.ResponseWriter, password string) bool {
	if n := utf8.RuneCountInString(password); n < 8 || n > 128 {
		http.Error(w, "Use a password of 8–128 characters.", http.StatusBadRequest)
		return false
	}
	if strings.TrimSpace(password) == "" {
		http.Error(w, "Use more than just spaces.", http.StatusBadRequest)
		return false
	}
	return true
}

func confirmedPassword(w http.ResponseWriter, password, confirmation string) bool {
	if password != norm.NFC.String(confirmation) {
		http.Error(w, "Passwords do not match.", http.StatusBadRequest)
		return false
	}
	return true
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
	var c struct {
		credentials
		PasswordConfirmation string `json:"passwordConfirmation"`
	}
	if !readAccountJSON(w, r, &c) || !c.validate(w) || !confirmedPassword(w, c.Password, c.PasswordConfirmation) {
		return
	}

	if !a.requireSignedOut(w, r) || !a.beginPasswordAttempt(w, r, "") {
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
	var c credentials
	if !readAccountJSON(w, r, &c) || !c.validate(w) {
		return
	}
	if !a.requireSignedOut(w, r) || !a.beginPasswordAttempt(w, r, c.Username) {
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
	err = a.db.Users().CreateSession(r.Context(), account, session)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Incorrect username or password.", http.StatusUnauthorized)
		return
	}
	if err != nil {
		a.handleAuthError(w, err)
		return
	}
	http.SetCookie(w, cookie)
	writeClient(w, &clients.Client{Username: account.Username}, http.StatusOK)
}

func (a *API) ChangePassword(w http.ResponseWriter, r *http.Request) {
	client, err := a.authenticate(r)
	if err != nil {
		a.handleAuthError(w, err)
		return
	}
	if client.Username == "" {
		a.handleAuthError(w, ErrUnauthorized)
		return
	}
	var c struct {
		CurrentPassword      string `json:"currentPassword"`
		NewPassword          string `json:"newPassword"`
		PasswordConfirmation string `json:"passwordConfirmation"`
	}
	if !readAccountJSON(w, r, &c) {
		return
	}
	current := norm.NFC.String(c.CurrentPassword)
	next := norm.NFC.String(c.NewPassword)
	if !validPassword(w, current) || !validPassword(w, next) || !confirmedPassword(w, next, c.PasswordConfirmation) {
		return
	}
	if !a.beginPasswordAttempt(w, r, client.Username) {
		return
	}
	defer func() { <-a.hashSlots }()
	account, err := a.db.Users().Account(r.Context(), client.Username)
	if err != nil {
		a.handleAuthError(w, err)
		return
	}
	if !passwordMatches(current, account.PasswordHash) {
		http.Error(w, "Incorrect current password.", http.StatusForbidden)
		return
	}

	cookie, session := newSession(r)
	hash := sha256.Sum256([]byte(cookieToken(r)))
	revoked, err := a.db.Users().ChangePassword(r.Context(), account, hash, passwordHash(next), session)
	if errors.Is(err, store.ErrNotFound) {
		a.handleAuthError(w, ErrUnauthorized)
		return
	}
	if err != nil {
		a.handleAuthError(w, err)
		return
	}
	for _, old := range revoked {
		a.sockets.revoke(old)
	}
	http.SetCookie(w, cookie)
	w.WriteHeader(http.StatusNoContent)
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
