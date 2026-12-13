package store_test

import (
	"crypto/sha256"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	store "tic-tac-chec/internal/web/persistence/sqlite"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func TestAccountMigrationKeepsExistingGuestHistory(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.db")
	old, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	migrations, err := goose.NewProvider(goose.DialectSQLite3, old, os.DirFS("migrations"))
	require.NoError(t, err)
	_, err = migrations.UpTo(ctx, 20260421000000)
	require.NoError(t, err)
	_, err = old.ExecContext(ctx, `
		INSERT INTO users (id, created_at) VALUES ('guest', '2026-05-01T12:00:00Z');
		INSERT INTO players (id, user_id) VALUES ('player', 'guest');
		INSERT INTO games (id, room_id, white_player_id, black_player_id, status, winner,
		                   state, created_at, updated_at, ended_at)
		SELECT 'win', 'room', 'player', id, 'finished', 'white', '{}',
		       '2026-05-01T12:00:00Z', '2026-05-01T12:03:00Z', '2026-05-01T12:03:00Z'
		FROM players WHERE bot_id = 'easy-v1';`)
	require.NoError(t, err)
	require.NoError(t, old.Close())

	db, err := store.NewStore(path)
	require.NoError(t, err)
	defer db.Close()
	guest, err := db.Users().Get(ctx, "guest")
	require.NoError(t, err)
	require.Empty(t, guest.Username)
	session := store.Session{TokenHash: sha256.Sum256([]byte("login")), ExpiresAt: time.Now().Add(time.Hour)}
	account := store.Account{UserID: guest.ID, Username: "Knight", PasswordHash: "hash"}
	require.NoError(t, db.Users().Register(ctx, account, session))
	member, _, err := db.Users().BySession(ctx, session.TokenHash)
	require.NoError(t, err)
	require.Equal(t, "2026-05-01T12:00:00Z", member.CreatedAt.Format(time.RFC3339))
	stats, history, err := db.Games().Profile(ctx, member.PlayerID)
	require.NoError(t, err)
	require.Equal(t, 1, stats.Wins)
	require.Len(t, history.Items, 1)
	require.Equal(t, "win", history.Items[0].GameID)
}

func TestAccountsSurviveReopenAndEnforceSessionExpiry(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "accounts.db")
	db, err := store.NewStore(path)
	require.NoError(t, err)
	guest, err := db.Users().Create(ctx)
	require.NoError(t, err)
	account := store.Account{UserID: guest.ID, Username: "Knight", PasswordHash: "hash"}
	session := store.Session{TokenHash: sha256.Sum256([]byte("session")), ExpiresAt: time.Now().Add(time.Hour)}
	require.NoError(t, db.Users().Register(ctx, account, session))
	require.NoError(t, db.Close())

	db, err = store.NewStore(path)
	require.NoError(t, err)
	defer db.Close()
	users := db.Users()
	found, err := users.Account(ctx, "knight")
	require.NoError(t, err)
	require.Equal(t, account, found)
	member, expiry, err := users.BySession(ctx, session.TokenHash)
	require.NoError(t, err)
	require.Equal(t, guest.PlayerID, member.PlayerID)
	require.Equal(t, session.ExpiresAt.Unix(), expiry.Unix())
	expired := store.Session{TokenHash: sha256.Sum256([]byte("expired")), ExpiresAt: time.Now().Add(-time.Second)}
	require.NoError(t, users.CreateSession(ctx, account, expired))
	_, _, err = users.BySession(ctx, expired.TokenHash)
	require.ErrorIs(t, err, store.ErrNotFound)
	require.NoError(t, users.DeleteSession(ctx, session.TokenHash))
	_, _, err = users.BySession(ctx, session.TokenHash)
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestPasswordChangeIsAtomic(t *testing.T) {
	ctx := t.Context()
	users := newTestStore(t).Users()
	guest, err := users.Create(ctx)
	require.NoError(t, err)
	account := store.Account{UserID: guest.ID, Username: "Knight", PasswordHash: "original"}
	session := store.Session{TokenHash: sha256.Sum256([]byte("login")), ExpiresAt: time.Now().Add(time.Hour)}
	require.NoError(t, users.Register(ctx, account, session))
	other, err := users.Create(ctx)
	require.NoError(t, err)
	otherSession := store.Session{TokenHash: sha256.Sum256([]byte("other")), ExpiresAt: session.ExpiresAt}
	require.NoError(t, users.Register(ctx, store.Account{UserID: other.ID, Username: "Rook", PasswordHash: "original"}, otherSession))

	// A session from a different account cannot authorize this change. An
	// insert that collides with it must roll back both the hash and logout.
	fresh := store.Session{TokenHash: sha256.Sum256([]byte("fresh")), ExpiresAt: session.ExpiresAt}
	_, err = users.ChangePassword(ctx, account, otherSession.TokenHash, "changed", fresh)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = users.ChangePassword(ctx, account, session.TokenHash, "changed", otherSession)
	require.Error(t, err)
	found, err := users.Account(ctx, account.Username)
	require.NoError(t, err)
	require.Equal(t, account, found)

	revoked, err := users.ChangePassword(ctx, account, session.TokenHash, "changed", fresh)
	require.NoError(t, err)
	require.Equal(t, [][32]byte{session.TokenHash}, revoked)
	_, _, err = users.BySession(ctx, otherSession.TokenHash)
	require.NoError(t, err)
	// A sign-in that verified the previous hash concurrently must not
	// recreate an old session after the password change commits.
	require.ErrorIs(t, users.CreateSession(ctx, account, session), store.ErrNotFound)
	_, err = users.ChangePassword(ctx, account, fresh.TokenHash, "stale", session)
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestAccountRegistrationIsAtomic(t *testing.T) {
	ctx := t.Context()
	users := newTestStore(t).Users()
	first, err := users.Create(ctx)
	require.NoError(t, err)
	second, err := users.Create(ctx)
	require.NoError(t, err)
	account := store.Account{UserID: first.ID, Username: "Bishop", PasswordHash: "first hash"}
	session := store.Session{TokenHash: sha256.Sum256([]byte("original")), ExpiresAt: time.Now().Add(time.Hour)}
	require.NoError(t, users.Register(ctx, account, session))

	// Failing the second insert must also roll back the account.
	other := store.Account{UserID: second.ID, Username: "Rook", PasswordHash: "second hash"}
	require.Error(t, users.Register(ctx, other, session))
	_, err = users.Account(ctx, "Rook")
	require.ErrorIs(t, err, store.ErrNotFound)
	session.TokenHash = sha256.Sum256([]byte("new"))
	other.UserID = first.ID
	require.ErrorIs(t, users.Register(ctx, other, session), store.ErrAccountExists)
	other.UserID = second.ID
	other.Username = "BISHOP"
	require.ErrorIs(t, users.Register(ctx, other, session), store.ErrAccountExists)
	_, _, err = users.BySession(ctx, session.TokenHash)
	require.ErrorIs(t, err, store.ErrNotFound)
	found, err := users.Account(ctx, "bishop")
	require.NoError(t, err)
	require.Equal(t, account, found)
}
