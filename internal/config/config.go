// Package config reads proxy settings from environment variables.
package config

import (
	"os"
	"strconv"
	"strings"
)

// Config holds all proxy settings.
type Config struct {
	DatabaseURL    string
	Addr           string
	Instance       string
	WebDir         string
	AllowedTokens  map[string]bool // X-Server-Unique-Token allowlist; empty allows all
	AllowedOrigins []string        // extra websocket origins; "*" allows any
	MaxChunkBytes  int64
	Forwarding     bool
}

// Load reads the configuration from the environment.
func Load() Config {
	c := Config{
		DatabaseURL:    env("DATABASE_URL", "postgres://cs2:cs2@localhost:5432/cs2?sslmode=disable"),
		Addr:           env("LISTEN_ADDR", ":8081"),
		Instance:       env("INSTANCE_ID", hostname()),
		WebDir:         env("WEB_DIR", "web/dist"),
		AllowedTokens:  map[string]bool{},
		AllowedOrigins: split(os.Getenv("ALLOWED_ORIGINS")),
		MaxChunkBytes:  int64(envInt("MAX_CHUNK_BYTES", 1<<20)),
		Forwarding:     env("FORWARDING", "true") == "true",
	}
	// Cloud Run sets PORT.
	if p := os.Getenv("PORT"); p != "" {
		c.Addr = ":" + p
	}
	for _, t := range split(os.Getenv("ALLOWED_UNIQUE_TOKENS")) {
		c.AllowedTokens[t] = true
	}
	return c
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return n
	}
	return def
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "proxy"
	}
	return h
}
