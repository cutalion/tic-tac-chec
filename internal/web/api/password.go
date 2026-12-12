package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

const (
	memoryKiB = 19 * 1024
	passes    = 2
	lanes     = 1
	saltSize  = 16
)

// Only accept parameters we issued. A damaged database row must never
// control how much work or memory a login consumes.
var hashPrefix = fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$", argon2.Version, memoryKiB, passes, lanes)

func passwordHash(password string) string {
	salt := make([]byte, saltSize)
	rand.Read(salt)
	return hashPrefix + base64.RawStdEncoding.EncodeToString(salt) + "$" + passwordKey(password, salt)
}

func passwordKey(password string, salt []byte) string {
	key := argon2.IDKey([]byte(password), salt, passes, memoryKiB, lanes, 32)
	return base64.RawStdEncoding.EncodeToString(key)
}

func passwordMatches(password, encoded string) bool {
	data, valid := strings.CutPrefix(encoded, hashPrefix)
	saltString, want, ok := strings.Cut(data, "$")
	salt, err := base64.RawStdEncoding.DecodeString(saltString)
	if !valid || !ok || err != nil || len(salt) != saltSize {
		// Do the same expensive work for unknown users and invalid hashes.
		passwordKey(password, make([]byte, saltSize))
		return false
	}
	got := passwordKey(password, salt)
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
