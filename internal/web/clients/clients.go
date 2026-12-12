package clients

import (
	"context"
	"log/slog"
	"time"

	store "tic-tac-chec/internal/web/persistence/sqlite"
)

type Client struct {
	ID        ClientID
	PlayerID  string
	CreatedAt time.Time
	Username  string
	ExpiresAt time.Time
}

type ClientID string

func (id ClientID) LogValue() slog.Value { return slog.StringValue(string(id)) }

const (
	BotClientID ClientID = "bot"
)

type ClientService interface {
	Create(ctx context.Context) (*Client, error)
	Lookup(ctx context.Context, id ClientID) (*Client, error)
	BySession(ctx context.Context, hash [32]byte) (*Client, error)
}

type clientService struct {
	users *store.UserStore
}

func NewService(users *store.UserStore) ClientService {
	return &clientService{
		users: users,
	}
}

func (s *clientService) Create(ctx context.Context) (*Client, error) {
	user, err := s.users.Create(ctx)
	if err != nil {
		return nil, err
	}
	return &Client{ID: ClientID(user.ID), PlayerID: user.PlayerID, CreatedAt: user.CreatedAt}, nil
}

func (s *clientService) Lookup(ctx context.Context, id ClientID) (*Client, error) {
	user, err := s.users.Get(ctx, string(id))
	if err != nil {
		return nil, err
	}
	// Only guests can authenticate with their original client ID.
	if user.Username != "" {
		return nil, store.ErrNotFound
	}
	return &Client{ID: ClientID(user.ID), PlayerID: user.PlayerID, CreatedAt: user.CreatedAt}, nil
}

func (s *clientService) BySession(ctx context.Context, hash [32]byte) (*Client, error) {
	user, expiresAt, err := s.users.BySession(ctx, hash)
	if err != nil {
		return nil, err
	}
	return &Client{
		ID: ClientID(user.ID), PlayerID: user.PlayerID, CreatedAt: user.CreatedAt,
		Username: user.Username, ExpiresAt: expiresAt,
	}, nil
}
