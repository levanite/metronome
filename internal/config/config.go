package config

import (
	"os"
	"strconv"
	"time"
)

const Version = "0.0.1"

type Config struct {
	Port                int
	Bind                string
	DBPath              string
	Passphrase          string
	PassphraseIsDefault bool
	Token               string
	CheckInterval       time.Duration
	CollectInterval     time.Duration
}

func Load() Config {
	passphrase, passSet := lookup("METRONOME_PASSPHRASE")

	port := 8080
	if v, ok := lookup("METRONOME_PORT"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			port = n
		}
	}

	checkInterval := 3 * time.Minute
	if v, ok := lookup("METRONOME_CHECK_INTERVAL"); ok {
		if d, err := time.ParseDuration(v); err == nil && d >= time.Second {
			checkInterval = d
		}
	}

	collectInterval := 5 * time.Minute
	if v, ok := lookup("METRONOME_COLLECT_INTERVAL"); ok {
		if d, err := time.ParseDuration(v); err == nil && d >= 10*time.Second {
			collectInterval = d
		}
	}

	cfg := Config{
		Port:                port,
		Bind:                getOr("METRONOME_BIND", "127.0.0.1"),
		DBPath:              getOr("METRONOME_DB", "./.metronome/state.json"),
		Passphrase:          passphrase,
		PassphraseIsDefault: !passSet,
		Token:               getOr("METRONOME_TOKEN", ""),
		CheckInterval:       checkInterval,
		CollectInterval:     collectInterval,
	}
	if !passSet {
		cfg.Passphrase = "dev-insecure-passphrase"
	}
	return cfg
}

// lookup treats empty strings as unset so `--env=FOO=` behaves like the
// variable was never provided.
func lookup(key string) (string, bool) {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return "", false
	}
	return v, true
}

func getOr(key, fallback string) string {
	if v, ok := lookup(key); ok {
		return v
	}
	return fallback
}
