// Package config provides small, dependency-free helpers for reading
// environment variables with explicit defaults and validation.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// String returns the trimmed environment value or def.
func String(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return strings.TrimSpace(v)
	}
	return def
}

// Required returns the environment value or an error naming the variable.
func Required(key string) (string, error) {
	v := String(key, "")
	if v == "" {
		return "", fmt.Errorf("environment variable %s wajib diisi", key)
	}
	return v, nil
}

// Int parses an integer environment value.
func Int(key string, def int) (int, error) {
	raw := String(key, "")
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s harus berupa angka: %w", key, err)
	}
	return n, nil
}

// Bool parses a boolean environment value.
func Bool(key string, def bool) (bool, error) {
	raw := String(key, "")
	if raw == "" {
		return def, nil
	}
	switch strings.ToLower(raw) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%s harus berupa boolean", key)
	}
}

// Duration parses a Go duration environment value.
func Duration(key string, def time.Duration) (time.Duration, error) {
	raw := String(key, "")
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s harus berupa durasi (mis. 15m): %w", key, err)
	}
	return d, nil
}

// List splits a comma-separated environment value.
func List(key string, def []string) []string {
	raw := String(key, "")
	if raw == "" {
		return def
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return def
	}
	return out
}

// Environment returns the deployment environment, defaulting to development.
func Environment() string {
	return String("APP_ENV", String("ENVIRONMENT", "development"))
}

// IsProduction reports whether the deployment is production.
func IsProduction() bool {
	return strings.EqualFold(Environment(), "production")
}

// ReadFileOrEnv reads the contents of a file path, or the literal value when
// the path is empty. It is used for PEM keys and secrets mounted as files.
// Literal env values may contain escaped \n sequences (common in .env files);
// these are normalized to real newlines for PEM/secret parsing.
func ReadFileOrEnv(pathKey, valueKey string) (string, error) {
	if path := String(pathKey, ""); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("membaca %s: %w", pathKey, err)
		}
		return string(b), nil
	}
	v := String(valueKey, "")
	if strings.Contains(v, "\\n") && !strings.Contains(v, "\n") {
		v = strings.ReplaceAll(v, "\\n", "\n")
	}
	return v, nil
}
