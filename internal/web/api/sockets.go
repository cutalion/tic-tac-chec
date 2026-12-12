package api

import (
	"context"
	"crypto/sha256"
	"net/http"
	"sync"

	"tic-tac-chec/internal/web/clients"

	"github.com/coder/websocket"
)

type socketSessions struct {
	mu     sync.Mutex
	active map[[32]byte]map[*http.Request]context.CancelFunc
}

func (s *socketSessions) watch(r *http.Request, hash [32]byte) (context.Context, func()) {
	ctx, cancel := context.WithCancel(r.Context())
	s.mu.Lock()
	if s.active == nil {
		s.active = make(map[[32]byte]map[*http.Request]context.CancelFunc)
	}
	if s.active[hash] == nil {
		s.active[hash] = make(map[*http.Request]context.CancelFunc)
	}
	s.active[hash][r] = cancel
	s.mu.Unlock()
	return ctx, func() {
		cancel()
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.active[hash], r)
		if len(s.active[hash]) == 0 {
			delete(s.active, hash)
		}
	}
}

func (s *socketSessions) revoke(hash [32]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, cancel := range s.active[hash] {
		cancel()
	}
}

// Watch before lookup so a concurrent sign-out cannot slip between the
// database check and registering a long-lived connection.
func (a *API) Socket(serve func(http.ResponseWriter, *http.Request, *clients.Client)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, fromCookie := requestToken(r)
		ctx, done := a.sockets.watch(r, sha256.Sum256([]byte(token)))
		defer done()
		client, err := a.lookup(r, token, fromCookie)
		if err != nil {
			a.handleAuthError(w, err)
			return
		}
		if !client.ExpiresAt.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, client.ExpiresAt)
			defer cancel()
		}
		serve(w, r.WithContext(ctx), client)
	}
}

func (a *API) acceptSocket(w http.ResponseWriter, r *http.Request, client *clients.Client) (*websocket.Conn, error) {
	// Cross-origin integrations use explicit guest tokens. Cookie-authenticated
	// sockets must come from our own origin.
	opts := &websocket.AcceptOptions{}
	if client.Username == "" {
		opts.OriginPatterns = a.allowedOrigins
	}
	return websocket.Accept(w, r, opts)
}
