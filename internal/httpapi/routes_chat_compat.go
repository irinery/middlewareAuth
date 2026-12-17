package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/irinery/middlewareAuth/internal/cloud"
	"github.com/irinery/middlewareAuth/internal/security"
)

type chatCompatRequest struct {
	Model           string              `json:"model"`
	Messages        []cloud.ChatMessage `json:"messages"`
	Stream          bool                `json:"stream"`
	ReasoningEffort string              `json:"reasoning_effort"`
}

func (h *Handler) handleChatCompat(w http.ResponseWriter, r *http.Request) {
	cfg := h.cfg.ChatCompat
	if !h.chatCompatEnabled() {
		writeChatCompatError(w, http.StatusNotFound, "not_found", "rota nao encontrada")
		return
	}
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	actual := sha256.Sum256([]byte(token))
	expected := sha256.Sum256([]byte(cfg.ClientToken))
	if !bearer || subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeChatCompatError(w, http.StatusUnauthorized, "invalid_api_key", "token do cliente invalido")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/v1/compat/openai/authorize" {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeChatCompatError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		authURL, err := h.chatPlan.Begin(r.Context())
		if err != nil {
			writeChatCompatError(w, http.StatusInternalServerError, "login_unavailable", "nao foi possivel iniciar o login")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"authorizationUrl": authURL})
		return
	}
	if r.URL.Path == "/v1/compat/openai/models" {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeChatCompatError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET")
			return
		}
		access, err := h.chatPlan.Access(r.Context())
		if err != nil {
			writeChatPlanError(w, err)
			return
		}
		_, catalog, err := h.chatPlanModels(r.Context(), access)
		if err != nil {
			writeChatPlanError(w, err)
			return
		}
		models := make([]map[string]any, 0, len(catalog))
		for _, model := range catalog {
			models = append(models, map[string]any{
				"id": model.ID, "display_name": model.DisplayName, "object": "model", "created": 0, "owned_by": "openai",
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": models})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeChatCompatError(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, h.cfg.HTTP.MaxBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request chatCompatRequest
	err := decoder.Decode(&request)
	if err == nil {
		err = decoder.Decode(new(json.RawMessage))
		if err == io.EOF {
			err = nil
		} else if err == nil {
			err = errors.New("mais de um valor JSON")
		}
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		writeChatCompatError(w, http.StatusRequestEntityTooLarge, "request_too_large", "payload excede o limite HTTP")
		return
	case err != nil || !request.valid():
		writeChatCompatError(w, http.StatusBadRequest, "invalid_request", "use o modelo anunciado e mensagens de texto sem streaming")
		return
	}

	access, err := h.chatPlan.Access(r.Context())
	if err != nil {
		writeChatPlanError(w, err)
		return
	}
	access, catalog, err := h.chatPlanModels(r.Context(), access)
	if err != nil {
		writeChatPlanError(w, err)
		return
	}
	model := resolveChatPlanModel(catalog, request.Model, cfg.Model)
	if model == "" {
		writeChatCompatError(w, http.StatusBadRequest, "model_not_available", "modelo fora do catalogo da conta; atualize a lista e selecione um ID de /models")
		return
	}
	transport := cloud.NewTransport(h.client)
	id, text, err := transport.CompleteChatPlanText(r.Context(), access, model, request.Messages)
	if security.Code(err) == "ERR_CLOUD_AUTH_REJECTED" {
		access, err = h.chatPlan.RenewRejected(r.Context(), access)
		if err == nil {
			id, text, err = transport.CompleteChatPlanText(r.Context(), access, model, request.Messages)
		}
	}
	if err != nil {
		writeChatPlanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "object": "chat.completion", "model": model,
		"choices": []map[string]any{{
			"index": 0, "finish_reason": "stop", "message": cloud.ChatMessage{Role: "assistant", Content: text},
		}},
	})
}

// Cache only a successful catalog for the access token that fetched it.
type chatPlanCatalog struct {
	sync.Mutex
	tokenHash [32]byte
	expires   time.Time
	models    []cloud.ChatPlanModel
}

func (h *Handler) chatPlanModels(ctx context.Context, access string) (string, []cloud.ChatPlanModel, error) {
	cache := &h.chatModels
	cache.Lock()
	defer cache.Unlock()

	digest := sha256.Sum256([]byte(access))
	if cache.tokenHash == digest && time.Now().Before(cache.expires) {
		return access, cache.models, nil
	}
	transport := cloud.NewTransport(h.client)
	models, err := transport.ListChatPlanModels(ctx, access)
	if security.Code(err) == "ERR_CLOUD_AUTH_REJECTED" {
		access, err = h.chatPlan.RenewRejected(ctx, access)
		if err == nil {
			models, err = transport.ListChatPlanModels(ctx, access)
		}
	}
	if err == nil {
		cache.tokenHash, cache.models, cache.expires = sha256.Sum256([]byte(access)), models, time.Now().Add(5*time.Minute)
	}
	return access, models, err
}

func resolveChatPlanModel(models []cloud.ChatPlanModel, selected, defaultModel string) string {
	selected = strings.TrimSpace(selected)
	if selected == "" {
		selected = defaultModel
	}
	for _, model := range models {
		if model.ID == selected {
			return model.ID
		}
	}
	normalize := func(name string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(name), "-", " ")), " ")
	}
	target := normalize(selected)
	resolved := ""
	for _, model := range models {
		if target != normalize(model.ID) && target != normalize(model.DisplayName) {
			continue
		}
		if resolved != "" {
			return ""
		}
		resolved = model.ID
	}
	return resolved
}

func (h *Handler) chatCompatEnabled() bool {
	cfg := h.cfg.ChatCompat
	bind := h.cfg.HTTP.BindAddr
	return cfg.Enabled() && (bind == "127.0.0.1" || bind == "localhost") && !h.clientTokens.Valid(cfg.ClientToken)
}

func (h *Handler) handleChatPlanCallback(w http.ResponseWriter, r *http.Request) {
	if !h.chatCompatEnabled() || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if err := h.chatPlan.Finish(r.Context(), r.URL.Query()); err != nil {
		http.Error(w, security.Public(err).Message, security.StatusCode(err))
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("Plano ChatGPT conectado para revisao de texto no middlewareAuth. Volte ao Handy e atualize os modelos. Uso e limites: https://chatgpt.com/settings/usage"))
}

func writeChatPlanError(w http.ResponseWriter, err error) {
	switch security.Code(err) {
	case "ERR_SIWC_LOGIN_REQUIRED", "ERR_CLOUD_AUTH_REJECTED":
		writeChatCompatError(w, http.StatusUnauthorized, "chatgpt_login_required", "conecte a conta e autorize o uso do plano ChatGPT")
	case "ERR_CHAT_PLAN_FORBIDDEN":
		writeChatCompatError(w, http.StatusForbidden, "chatgpt_permission_denied", "o ChatGPT recusou a permissao do plano para esta chamada")
	case "ERR_CLOUD_RATE_LIMITED":
		writeChatCompatError(w, http.StatusTooManyRequests, "rate_limit", "limite do plano ChatGPT atingido")
	case "ERR_CLOUD_TIMEOUT":
		writeChatCompatError(w, http.StatusGatewayTimeout, "upstream_timeout", "timeout da API OpenAI")
	case "ERR_CONTEXT_CANCELLED":
		writeChatCompatError(w, http.StatusRequestTimeout, "request_cancelled", "request cancelado")
	default:
		writeChatCompatError(w, http.StatusBadGateway, "upstream_error", "ChatGPT recusou a chamada ou esta indisponivel")
	}
}

func (r chatCompatRequest) valid() bool {
	if r.Stream || (r.ReasoningEffort != "" && r.ReasoningEffort != "none") {
		return false
	}
	hasUser := false
	for _, message := range r.Messages {
		switch message.Role {
		case "user":
			hasUser = true
		case "system", "developer", "assistant":
		default:
			return false
		}
		if strings.TrimSpace(message.Content) == "" {
			return false
		}
	}
	return hasUser
}

func writeChatCompatError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{"type": code, "code": code, "message": message},
	})
}
