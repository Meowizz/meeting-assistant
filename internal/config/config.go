// Package config загружает настройки базы данных и внешних клиентов из окружения.
package config

import "strings"

// Config содержит строку подключения к PostgreSQL и имена провайдеров speech и LLM.
type Config struct {
	DatabaseURL    string
	SpeechProvider string
	LLMProvider    string
}

// FromEnv читает DATABASE_URL, SPEECH_PROVIDER и LLM_PROVIDER через getenv.
// Для каждого незаданного провайдера выбирает mock.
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
