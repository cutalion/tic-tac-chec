package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

type User struct {
	ID        string
	PlayerID  string
	CreatedAt time.Time
	Username  string
}

type UserStore struct {
	db *sql.DB
}

const (
	insertUserSQL = `INSERT INTO users (id, created_at) VALUES (?, ?)`
	selectUserSQL = `
		SELECT users.id, players.id, users.created_at, COALESCE(accounts.username, '')
		FROM users JOIN players ON users.id = players.user_id
		LEFT JOIN accounts ON accounts.user_id = users.id WHERE users.id = ?`
)

func (s *UserStore) Create(ctx context.Context) (User, error) {
	userId := uuid.Must(uuid.NewV7()).String()
	playerID := uuid.Must(uuid.NewV7()).String()
	createdAt := time.Now()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()

	if _, err = tx.ExecContext(ctx, insertUserSQL, userId, formatTime(createdAt)); err != nil {
		return User{}, err
	}

	if _, err = tx.ExecContext(ctx, insertPlayerSQL, playerID, userId, nil); err != nil {
		return User{}, err
	}

	if err := tx.Commit(); err != nil {
		return User{}, err
	}

	return User{ID: userId, PlayerID: playerID, CreatedAt: createdAt}, nil
}

func (s *UserStore) Get(ctx context.Context, id string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, selectUserSQL, id))
}

func scanUser(row rowScanner, extra ...any) (User, error) {
	var user User
	var createdAtStr string
	fields := []any{&user.ID, &user.PlayerID, &createdAtStr, &user.Username}
	if err := row.Scan(append(fields, extra...)...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	createdAt, err := parseTime(createdAtStr)
	if err != nil {
		return User{}, err
	}
	user.CreatedAt = createdAt
	return user, nil
}
