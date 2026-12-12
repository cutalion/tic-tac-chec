package api

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"time"

	"tic-tac-chec/internal/web/clients"
	store "tic-tac-chec/internal/web/persistence/sqlite"
)

var ErrUnauthorized = errors.New("unauthorized")

func bearerToken(r *http.Request) string {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return token
	}
	return ""
}

func cookieToken(r *http.Request) string {
	if cookie, err := r.Cookie(sessionCookie(r).Name); err == nil {
		return cookie.Value
	}
	return ""
}

// Explicit credentials retain the existing guest API's precedence. Never
// fall back to a signed-in browser's cookie on a bad guest token.
func requestToken(r *http.Request) (token string, fromCookie bool) {
	if token := r.URL.Query().Get("token"); token != "" {
		return token, false
	}
	if r.Header.Get("Authorization") != "" {
		return bearerToken(r), false
	}
	return cookieToken(r), true
}

func (a *API) authenticate(r *http.Request) (*clients.Client, error) {
	token, fromCookie := requestToken(r)
	return a.lookup(r, token, fromCookie)
}

func (a *API) lookup(r *http.Request, token string, fromCookie bool) (*clients.Client, error) {
	if token == "" {
		return nil, ErrUnauthorized
	}
	var c *clients.Client
	var err error
	if fromCookie {
		c, err = a.clients.BySession(r.Context(), sha256.Sum256([]byte(token)))
	} else {
		c, err = a.clients.Lookup(r.Context(), clients.ClientID(token))
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUnauthorized
	}
	return c, err
}

const sessionLifetime = 30 * 24 * time.Hour

func sessionCookie(r *http.Request) *http.Cookie {
	// Caddy terminates TLS. Plain HTTP is used by the local dev server.
	secure := r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
	name := "ttc-session"
	if secure {
		name = "__Host-ttc-session"
	}
	return &http.Cookie{Name: name, Path: "/", HttpOnly: true, Secure: secure,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionLifetime.Seconds())}
}

func (a *API) handleAuthError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrUnauthorized) {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}

	http.Error(w, "internal server error", http.StatusInternalServerError)
}
