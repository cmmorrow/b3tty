package auth

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGenerateToken(t *testing.T) {
	token, err := GenerateToken(10)
	assert.NoError(t, err)
	assert.Len(t, token, 10)

	token2, err := GenerateToken(10)
	assert.NoError(t, err)
	assert.NotEqual(t, token, token2)

	emptyToken, err := GenerateToken(0)
	assert.NoError(t, err)
	assert.Len(t, emptyToken, 0)

	_, err = GenerateToken(-3)
	assert.Error(t, errors.New("generate token: length is less than zero"))

	longToken, err := GenerateToken(1000)
	assert.NoError(t, err)
	assert.Len(t, longToken, 1000)
}

func TestValidToken(t *testing.T) {
	tests := []struct {
		name        string
		queryToken  string
		serverToken string
		expected    bool
	}{
		{
			name:        "matching tokens pass",
			queryToken:  "abc123",
			serverToken: "abc123",
			expected:    true,
		},
		{
			name:        "mismatched tokens are rejected",
			queryToken:  "wrong",
			serverToken: "abc123",
			expected:    false,
		},
		{
			name:        "no-auth mode: both empty strings match",
			queryToken:  "",
			serverToken: "",
			expected:    true,
		},
		{
			name:        "token present but server has no-auth empty token",
			queryToken:  "sometoken",
			serverToken: "",
			expected:    false,
		},
		{
			name:        "token absent but server expects a token",
			queryToken:  "",
			serverToken: "expected",
			expected:    false,
		},
		{
			name:        "case-sensitive: differing case is rejected",
			queryToken:  "ABC123",
			serverToken: "abc123",
			expected:    false,
		},
		{
			name:        "long token matches correctly",
			queryToken:  strings.Repeat("x", 256),
			serverToken: strings.Repeat("x", 256),
			expected:    true,
		},
		{
			name:        "token with special characters matches",
			queryToken:  "t0k!@#$%",
			serverToken: "t0k!@#$%",
			expected:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := url.Values{}
			if tt.queryToken != "" {
				q.Set("token", tt.queryToken)
			}
			assert.Equal(t, tt.expected, ValidToken(q.Get("token"), tt.serverToken))
		})
	}
}
