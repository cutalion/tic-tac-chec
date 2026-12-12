package api

type clientResponse struct {
	Token    string `json:"token,omitempty"`
	Username string `json:"username,omitempty"`
}

type lobbyResponse struct {
	ID string `json:"id"`
}
