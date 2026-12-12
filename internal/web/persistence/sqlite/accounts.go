package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Account struct {
	UserID       string
	Username     string
	PasswordHash string
}

type Session struct {
	TokenHash [32]byte
	ExpiresAt time.Time
}

var ErrAccountExists = errors.New("account already exists")

func (s *UserStore) Account(ctx context.Context, username string) (Account, error) {
	var account Account
	err := s.db.QueryRowContext(ctx, `
		SELECT user_id, username, password_hash FROM accounts WHERE username = ?`, username).
		Scan(&account.UserID, &account.Username, &account.PasswordHash)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, ErrNotFound
	}
	return account, err
}

// Register upgrades the guest in place. Never leave the guest locked out
// without a session, or replace credentials if two registrations race.
func (s *UserStore) Register(ctx context.Context, account Account, session Session) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var id string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO accounts (user_id, username, password_hash) VALUES (?, ?, ?)
		ON CONFLICT DO NOTHING RETURNING user_id`,
		account.UserID, account.Username, account.PasswordHash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAccountExists
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, insertSessionSQL, session.TokenHash[:], id, session.ExpiresAt.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

const insertSessionSQL = `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES (?, ?, ?)`

func (s *UserStore) CreateSession(ctx context.Context, userID string, session Session) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at <= unixepoch()"); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, insertSessionSQL, session.TokenHash[:], userID, session.ExpiresAt.Unix())
	return err
}

func (s *UserStore) BySession(ctx context.Context, hash [32]byte) (User, time.Time, error) {
	var expires int64
	user, err := scanUser(s.db.QueryRowContext(ctx, `
		SELECT users.id, players.id, users.created_at, accounts.username, sessions.expires_at
		FROM users JOIN players ON users.id = players.user_id
		JOIN accounts ON accounts.user_id = users.id
		JOIN sessions ON sessions.user_id = accounts.user_id
		WHERE sessions.token_hash = ? AND sessions.expires_at > unixepoch()`, hash[:]), &expires)
	return user, time.Unix(expires, 0), err
}

func (s *UserStore) DeleteSession(ctx context.Context, hash [32]byte) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash = ?", hash[:])
	return err
}
