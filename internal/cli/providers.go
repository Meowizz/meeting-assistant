package cli

import (
	"errors"

	"github.com/Meowizz/meeting-assistant/internal/demo"
	"github.com/Meowizz/meeting-assistant/internal/worker"
)

func configuredSpeech(provider string) (worker.SpeechClient, error) {
	switch provider {
	case "mock":
		return demo.Speech{}, nil
	default:
		return nil, errors.New("unsupported SPEECH_PROVIDER: use mock")
	}
}

func configuredLLM(provider string) (worker.LLMClient, error) {
	switch provider {
	case "mock":
		return demo.LLM{}, nil
	default:
		return nil, errors.New("unsupported LLM_PROVIDER: use mock")
	}
}
