package router

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRedactURI(t *testing.T) {
	uri := "/api/signin?UserName=player&pass%77ord=secret&token=first&token=second&difficulty=easy"
	require.Equal(t, "/api/signin?UserName=%5BFILTERED%5D&difficulty=easy&password=%5BFILTERED%5D&token=%5BFILTERED%5D", redactURI(uri))
	require.Equal(t, "/api/profile?cursor=a%20b", redactURI("/api/profile?cursor=a%20b"))
}
