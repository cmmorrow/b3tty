// Package auth makes and checks b3tty's access tokens: the run token a
// server starts with and each persistent session's own token.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"math/big"
)

// TOKEN_LENGTH is the length of a run token and of a session's token.
const TOKEN_LENGTH = 24

// GenerateToken returns a cryptographically random alphanumeric string of the
// given length. It returns an error if length is negative or if the underlying
// random number generator fails.
func GenerateToken(length int) (string, error) {
	if length < 0 {
		return "", errors.New("generate token: length is less than zero")
	}
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	result := make([]byte, length)
	charsetLength := big.NewInt(int64(len(charset)))
	for i := range result {
		randomInt, err := rand.Int(rand.Reader, charsetLength)
		if err != nil {
			return "", err
		}
		result[i] = charset[randomInt.Int64()]
	}
	return string(result), nil
}

// ValidToken reports whether the token sent with a request matches the
// expected server token. The comparison is constant-time so response timing
// can't reveal how much of a guess was right.
func ValidToken(q string, serverToken string) bool {
	return subtle.ConstantTimeCompare([]byte(q), []byte(serverToken)) == 1
}
