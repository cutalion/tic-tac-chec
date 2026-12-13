package api

import (
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

type passwordAttempts struct {
	mu     sync.Mutex
	reset  time.Time
	counts map[string]int
}

func (p *passwordAttempts) allow(now time.Time, addr, username string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !now.Before(p.reset) {
		p.reset = now.Add(time.Minute)
		p.counts = make(map[string]int)
	}
	ip := "ip:" + addr
	if p.counts[ip] >= 30 {
		return false
	}
	p.counts[ip]++
	if username == "" {
		return true // Signup must not count against an existing account.
	}
	key := "user:" + strings.ToLower(username)
	p.counts[key]++
	return p.counts[key] <= 8
}

func passwordClientIP(r *http.Request) string {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	// The deployed web process is private to Compose. Caddy sets the
	// rightmost address and overwrites untrusted forwarding headers.
	if peer.Addr().IsPrivate() {
		forwarded := r.Header.Get("X-Forwarded-For")
		last := forwarded[strings.LastIndexByte(forwarded, ',')+1:]
		if ip, err := netip.ParseAddr(strings.TrimSpace(last)); err == nil {
			return ip.String()
		}
	}
	return peer.Addr().String()
}

func (a *API) requireSignedOut(w http.ResponseWriter, r *http.Request) bool {
	if _, err := a.lookup(r, cookieToken(r), true); !errors.Is(err, ErrUnauthorized) {
		if err != nil {
			a.handleAuthError(w, err)
		} else {
			http.Error(w, "Already signed in. Reload to continue.", http.StatusConflict)
		}
		return false
	}
	return true
}

func (a *API) beginPasswordAttempt(w http.ResponseWriter, r *http.Request, username string) bool {
	if !a.attempts.allow(time.Now(), passwordClientIP(r), username) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "Too many attempts. Try again in a minute.", http.StatusTooManyRequests)
		return false
	}
	select {
	case a.hashSlots <- struct{}{}:
		return true
	default:
		w.Header().Set("Retry-After", "2")
		http.Error(w, "The server is busy. Try again shortly.", http.StatusServiceUnavailable)
		return false
	}
}
