package app

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	usernamePattern = regexp.MustCompile(`^[a-z0-9_]{3,20}$`)
	avatarPalette   = []string{
		"#8b5cf6", "#22d3ee", "#f472b6", "#34d399",
		"#f59e0b", "#60a5fa", "#fb7185", "#a78bfa",
	}
)

func normalizeUsername(raw string) (string, error) {
	username := strings.ToLower(strings.TrimSpace(raw))
	if !usernamePattern.MatchString(username) {
		return "", errors.New("username must be 3–20 characters using letters, numbers or underscores")
	}
	return username, nil
}

func cleanDisplayName(raw string) (string, error) {
	name := strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw))
	name = strings.Join(strings.Fields(name), " ")

	if n := utf8.RuneCountInString(name); n < 1 || n > 32 {
		return "", errors.New("display name must be between 1 and 32 characters")
	}
	return name, nil
}

func validatePassword(password string) error {
	if utf8.RuneCountInString(password) < 8 {
		return errors.New("password must be at least 8 characters")
	}
	if len(password) > 72 {
		return errors.New("password must be 72 bytes or fewer")
	}
	return nil
}

// cleanMessage trims a message, strips unsafe control characters while keeping
// newlines and tabs, and enforces the maximum length.
func cleanMessage(raw string) (string, error) {
	body := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	body = strings.ReplaceAll(body, "\r", "\n")
	body = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, body)

	if body == "" {
		return "", errors.New("message cannot be empty")
	}
	if utf8.RuneCountInString(body) > 2000 {
		return "", errors.New("message is too long (maximum 2000 characters)")
	}
	return body, nil
}

func avatarColorFor(username string) string {
	var hash uint32 = 2166136261
	for _, r := range username {
		hash ^= uint32(r)
		hash *= 16777619
	}
	return avatarPalette[int(hash)%len(avatarPalette)]
}
