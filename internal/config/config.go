package config

import "strings"

type Config struct {
	DatabaseURL    string
	SpeechProvider string
	LLMProvider    string
}

func FromEnv(getenv func(string) string) Config {
	cfg := Config{
		DatabaseURL:    strings.TrimSpace(getenv("DATABASE_URL")),
		SpeechProvider: getenv("SPEECH_PROVIDER"),
		LLMProvider:    getenv("LLM_PROVIDER"),
	}
	if cfg.SpeechProvider == "" {
		cfg.SpeechProvider = "mock"
	}
	if cfg.LLMProvider == "" {
		cfg.LLMProvider = "mock"
	}
	return cfg
}
