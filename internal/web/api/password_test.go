package api

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPasswordHash(t *testing.T) {
	// A long, multi-byte passphrase with meaningful leading/trailing spaces.
	password := " " + strings.Repeat("♞", 40) + " end "
	first, second := passwordHash(password), passwordHash(password)
	require.NotEqual(t, first, second)
	require.NotContains(t, first, password)
	require.True(t, strings.HasPrefix(first, "$argon2id$v=19$m=19456,t=2,p=1$"))
	require.True(t, passwordMatches(password, first))
	require.False(t, passwordMatches(strings.TrimSpace(password), first))
	require.False(t, passwordMatches(password+"x", first))
	require.False(t, passwordMatches(password, ""))
	require.False(t, passwordMatches(password, hashPrefix+"!!!$invalid"))
	require.False(t, passwordMatches(password, strings.Replace(first, "19456", "999999999", 1)))
}

func TestPasswordAttemptWindow(t *testing.T) {
	now := time.Now()
	var attempts passwordAttempts
	for range 30 {
		require.True(t, attempts.allow(now, "192.0.2.1", ""))
	}
	require.False(t, attempts.allow(now, "192.0.2.1", "user"))
	require.True(t, attempts.allow(now, "192.0.2.2", "user"))
	require.True(t, attempts.allow(now.Add(time.Minute), "192.0.2.1", "user"))
}
