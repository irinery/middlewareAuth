package cloud

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/irinery/middlewareAuth/internal/codex"
	"github.com/irinery/middlewareAuth/internal/security"
)

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatPlanModel struct {
	ID          string `json:"slug"`
	DisplayName string `json:"display_name"`
	Visibility  string `json:"visibility"`
}

func (t *Transport) ListChatPlanModels(ctx context.Context, token string) ([]ChatPlanModel, error) {
	raw, err := t.request(ctx, openAI, token, "", http.MethodGet, "/v1/models", nil)
	if err != nil {
		return nil, err
	}
	var catalog struct {
		Models []ChatPlanModel `json:"models"`
	}
	if json.Unmarshal(raw, &catalog) != nil || catalog.Models == nil {
		return nil, security.NewError("ERR_CLOUD_RESPONSE_INVALID", "catalogo do ChatGPT invalido", http.StatusBadGateway)
	}
	models := make([]ChatPlanModel, 0, len(catalog.Models))
	seen := make(map[string]bool, len(catalog.Models))
	for _, item := range catalog.Models {
		if item.Visibility == "list" && strings.TrimSpace(item.ID) != "" && !seen[item.ID] {
			models = append(models, item)
			seen[item.ID] = true
		}
	}
	return models, nil
}

func (t *Transport) CompleteChatPlanText(ctx context.Context, token, model string, messages []ChatMessage) (string, string, error) {
	input := make([]ChatMessage, len(messages))
	copy(input, messages)
	for i := range input {
		if input[i].Role == "system" {
			input[i].Role = "developer"
		}
	}
	body := map[string]any{
		"model": model, "input": input, "store": false, "stream": true,
		"instructions": "Perform only the transcript cleanup requested by this local dictation client. Return plain text and preserve the speaker's intent.",
	}
	if model == "gpt-6-luna" {
		body["reasoning"] = map[string]string{"effort": "none"}
	}
	raw, err := t.request(ctx, openAI, token, "", http.MethodPost, "/v1/responses", body)
	if err != nil {
		return "", "", err
	}
	events, err := codex.ParseSSE(strings.NewReader(string(raw)), 1<<20)
	if err != nil {
		return "", "", err
	}
	var text strings.Builder
	for _, event := range events {
		var payload struct {
			Delta    string `json:"delta"`
			Response struct {
				ID    string `json:"id"`
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			} `json:"response"`
		}
		switch event.Type {
		case "response.output_text.delta", "response.completed", "response.failed":
			if json.Unmarshal([]byte(event.Payload), &payload) != nil {
				return "", "", security.NewError("ERR_CLOUD_RESPONSE_INVALID", "evento do ChatGPT invalido", http.StatusBadGateway)
			}
		}
		switch event.Type {
		case "response.output_text.delta":
			text.WriteString(payload.Delta)
		case "response.completed":
			if strings.TrimSpace(text.String()) != "" {
				return payload.Response.ID, text.String(), nil
			}
		case "response.failed":
			if payload.Response.Error.Code == "subscription_sharing_usage_limit_exceeded" {
				return "", "", security.NewError("ERR_CLOUD_RATE_LIMITED", "limite do plano ChatGPT atingido", http.StatusTooManyRequests)
			}
			return "", "", security.NewError("ERR_CLOUD_PROVIDER_FAILED", "ChatGPT recusou a chamada", http.StatusBadGateway)
		case "response.incomplete", "error":
			return "", "", security.NewError("ERR_CLOUD_RESPONSE_INVALID", "resposta do ChatGPT incompleta", http.StatusBadGateway)
		}
	}
	return "", "", security.NewError("ERR_CLOUD_RESPONSE_INVALID", "ChatGPT nao retornou texto completo", http.StatusBadGateway)
}
