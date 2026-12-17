package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/irinery/middlewareAuth/internal/auth"
	"github.com/irinery/middlewareAuth/internal/config"
)

func TestChatCompatContract(t *testing.T) {
	const base = "/v1/compat/openai"
	const body = `{"model":"gpt-6-luna","messages":[{"role":"user","content":"bom dia tudo bem"}],"stream":false,"reasoning_effort":"none"}`
	h := testHandler(t)
	cfg := config.ChatCompatConfig{
		ClientToken: "test-chat-compat-token-for-this-route", Model: "gpt-6-luna",
	}
	const oauthAccess = "test-provider-access-token"
	calls := 0
	upstreamStatus := http.StatusOK
	wantModel := cfg.Model
	h.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+oauthAccess {
			t.Fatal("destino ou autenticacao do upstream incorretos")
		}
		if r.Method == http.MethodGet && r.URL.String() == "https://api.openai.com/v1/models" {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"models":[{"slug":"gpt-6-luna","display_name":"GPT-6 Luna","visibility":"list"},{"slug":"gpt-6.1-sol","display_name":"GPT-6.1 Sol","visibility":"list"},{"slug":"hidden","visibility":"hidden"}]}`))}, nil
		}
		if r.Method != http.MethodPost || r.URL.String() != "https://api.openai.com/v1/responses" {
			t.Fatal("destino incorreto")
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request["model"] != wantModel || request["stream"] != true || request["store"] != false || request["input"] == nil {
			t.Fatalf("parametros do upstream incorretos: %#v", request)
		}
		reply := `data: {"type":"response.output_text.delta","delta":"Bom dia, tudo bem?"}`

		reply += "\n\n" + `data: {"type":"response.completed","response":{"id":"resp_test"}}` + "\n\n"
		if upstreamStatus != http.StatusOK {
			reply = oauthAccess
		}
		return &http.Response{StatusCode: upstreamStatus, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}
	call := func(method, path, token, input string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(input))
		r.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(w, r)
		return w
	}
	expect := func(w *httptest.ResponseRecorder, status int, fragment string) {
		t.Helper()
		if w.Code != status || !strings.Contains(w.Body.String(), fragment) || strings.Contains(w.Body.String(), oauthAccess) {
			t.Fatalf("resposta inesperada: status=%d body=%s", w.Code, w.Body)
		}
	}

	expect(call("GET", base+"/models", cfg.ClientToken, ""), 404, "not_found")
	h.cfg.ChatCompat = cfg
	expect(call("GET", base+"/models", handlerTestToken, ""), 401, "invalid_api_key")
	expect(call("GET", "/v1/projects/example/llm/providers", cfg.ClientToken, ""), 401, "ERR_MIDDLEWARE_UNAUTHORIZED")
	expect(call("GET", base+"/models", cfg.ClientToken, ""), 401, "chatgpt_login_required")
	if _, err := h.store.SaveProviderCredential(context.Background(), "chatgpt-plan", "oauth", "chat-compat", "default", auth.StoredOAuthCredential{
		Access: oauthAccess, Refresh: "test-refresh", AccountID: "test-user",
		Expires: time.Now().Add(time.Hour).UnixMilli(), Scopes: "chatgpt.tokens.use.direct",
	}); err != nil {
		t.Fatal(err)
	}
	catalog := call("GET", base+"/models", cfg.ClientToken, "")
	expect(catalog, 200, `"id":"gpt-6-luna"`)
	expect(catalog, 200, `"id":"gpt-6.1-sol"`)
	if strings.Contains(catalog.Body.String(), "hidden") {
		t.Fatalf("catalogo publicou modelo oculto: %s", catalog.Body)
	}
	expect(call("GET", base+"/models", cfg.ClientToken, ""), 200, `"id":"gpt-6.1-sol"`)
	expect(call("POST", base+"/chat/completions", cfg.ClientToken, body+` {}`), 400, "invalid_request")
	expect(call("POST", base+"/chat/completions", cfg.ClientToken, strings.Replace(body, cfg.Model, "outro", 1)), 400, "model_not_available")
	expect(call("POST", base+"/chat/completions", cfg.ClientToken, strings.Replace(body, "false", "true", 1)), 400, "invalid_request")
	if calls != 1 {
		t.Fatalf("requests invalidos ou de catalogo chegaram ao upstream: %d", calls)
	}
	expect(call("POST", base+"/chat/completions", cfg.ClientToken, body), 200, `"content":"Bom dia, tudo bem?"`)
	expect(call("POST", base+"/chat/completions", cfg.ClientToken, strings.Replace(body, cfg.Model, "gpt-6 Luna", 1)), 200, `"model":"gpt-6-luna"`)
	wantModel = "gpt-6.1-sol"
	expect(call("POST", base+"/chat/completions", cfg.ClientToken, strings.Replace(body, cfg.Model, "GPT-6.1 Sol", 1)), 200, `"model":"gpt-6.1-sol"`)
	wantModel = cfg.Model
	upstreamStatus = http.StatusTooManyRequests
	expect(call("POST", base+"/chat/completions", cfg.ClientToken, body), 429, "rate_limit")
}
