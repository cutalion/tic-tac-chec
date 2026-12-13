package router

import (
	"net/http"
	"tic-tac-chec/internal/web/api"
	"tic-tac-chec/internal/web/config"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

func New(a *api.API, cfg config.Config) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestLogger(RedactingLogFormatter))
	r.Use(corsMiddleware(*cfg.Server))

	r.Route("/api", func(r chi.Router) {
		r.Use(middleware.SetHeader("Cache-Control", "no-store"))
		r.Group(func(r chi.Router) {
			r.Use(http.NewCrossOriginProtection().Handler)
			r.Post("/session", a.ResumeSession)
			r.Post("/signup", a.SignUp)
			r.Post("/signin", a.SignIn)
			r.Post("/change-password", a.ChangePassword)
			r.Post("/signout", a.SignOut)
		})
		r.Post("/clients", a.CreateClient)
		r.Post("/lobbies", a.CreateLobby)
		r.Post("/bot-game", a.BotGame)
		r.Get("/me", a.Me)
		r.Get("/profile", a.Profile)
		r.Get("/profile/history", a.ProfileHistory)
	})

	r.Route("/ws", func(r chi.Router) {
		r.Get("/lobby", a.Socket(a.DefaultLobby))
		r.Get("/lobby/{id}", a.Socket(a.Lobby))
		r.Get("/room/{id}", a.Socket(a.Room))
	})

	registerStaticRoutes(r, cfg)

	return r
}
