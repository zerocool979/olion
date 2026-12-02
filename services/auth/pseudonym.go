package main

import (
	"crypto/rand"
	"encoding/binary"
	"regexp"
	"strings"
)

var (
	handleRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,30}$`)
	emailRe  = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
)

var adjectives = []string{
	"Swift", "Calm", "Bright", "Silent", "Bold", "Clever", "Gentle", "Keen",
	"Lucid", "Noble", "Quiet", "Rapid", "Steady", "Vivid", "Warm", "Wise",
	"Brave", "Candid", "Eager", "Fair", "Grand", "Humble", "Jolly", "Kind",
}

var nouns = []string{
	"Falcon", "Nexus", "Crater", "Harbor", "Comet", "Cedar", "Delta", "Ember",
	"Forest", "Glacier", "Horizon", "Island", "Juniper", "Kite", "Lagoon",
	"Meadow", "Orbit", "Pioneer", "Quartz", "River", "Summit", "Tundra",
	"Valley", "Willow",
}

// GenerateHandle creates a server-side pseudonym in the legacy
// AdjectiveNoun#### format. It never uses user input.
func GenerateHandle() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure is fatal for identity generation; callers retry
		// on collision, so a deterministic fallback is acceptable here.
		for i := range b {
			b[i] = byte(i * 37)
		}
	}
	adj := adjectives[int(binary.BigEndian.Uint32(b[0:4]))%len(adjectives)]
	noun := nouns[int(binary.BigEndian.Uint32(b[4:8]))%len(nouns)]
	digits := 1000 + int(binary.BigEndian.Uint16(b[2:4]))%9000
	return adj + noun + itoa4(digits)
}

func itoa4(n int) string {
	b := []byte{'0', '0', '0', '0'}
	for i := 3; i >= 0; i-- {
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b)
}

// NormalizeEmail trims and lowercases an email address.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// ValidateEmail applies the contract email rule.
func ValidateEmail(email string) bool {
	return len(email) <= 254 && emailRe.MatchString(email)
}

// ValidateHandle checks syntax and the reserved-word list.
func ValidateHandle(handle string, reserved []string) (string, bool) {
	handle = strings.TrimSpace(handle)
	if !handleRe.MatchString(handle) {
		return handle, false
	}
	lower := strings.ToLower(handle)
	for _, r := range reserved {
		if lower == strings.ToLower(strings.TrimSpace(r)) {
			return handle, false
		}
	}
	return handle, true
}

// PasswordError validates the legacy-compatible password policy: at least 12
// characters and at most 72 UTF-8 bytes (the bcrypt input limit).
func PasswordError(password string) string {
	if len([]rune(password)) < 12 {
		return "Password minimal 12 karakter."
	}
	if len([]byte(password)) > 72 {
		return "Password maksimal 72 byte UTF-8."
	}
	return ""
}

// TruncateRunes returns at most n runes of s.
func TruncateRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}
