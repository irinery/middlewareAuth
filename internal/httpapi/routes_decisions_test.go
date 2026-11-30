package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecisionProvidersHaveSeparateHTTPContractAndEncryptedCredentials(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer test-") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") == "Bearer test-openai-key" {
				w.Write([]byte(`{"object":"list","data":[{"id":"gpt-6-luna"}]}`))
				return
			}
			w.Write([]byte(`{"models":[{"name":"jev-latest"}]}`))
		case "/api/v1/key":
			w.Write([]byte(`{"data":{"label":"test"}}`))
		case "/v1/decisions":
			var request struct {
				Model     string `json:"model"`
				Input     string `json:"input"`
				Questions []struct {
					Name         string `json:"name"`
					Type         string `json:"type"`
					Instructions string `json:"instructions"`
					Choices      []struct {
						Value       string `json:"value"`
						Description string `json:"description"`
					} `json:"choices"`
					Levels []struct {
						Label string `json:"label"`
					} `json:"levels"`
				} `json:"questions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode OpenAI decision request: %v", err)
			}
			if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-openai-key" ||
				request.Model != "gpt-6-luna" || !strings.Contains(request.Input, "Cobrado duas vezes") || len(request.Questions) != 4 {
				t.Errorf("OpenAI decision request: method=%s body=%#v", r.Method, request)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			refund, route, urgency, withheld := request.Questions[0], request.Questions[1], request.Questions[2], request.Questions[3]
			if refund.Name != "refund" || refund.Type != "predicate" || refund.Instructions != "A pessoa pede reembolso?" ||
				route.Name != "route" || route.Type != "choice" || len(route.Choices) != 2 ||
				route.Choices[0].Value != "billing" || route.Choices[0].Description != "Cobrança" ||
				urgency.Name != "urgency" || urgency.Type != "score" || len(urgency.Levels) != 2 || urgency.Levels[0].Label != "baixa" ||
				withheld.Name != "withheld" || withheld.Type != "predicate" {
				t.Errorf("OpenAI questions: %#v", request.Questions)
			}
			w.Write([]byte(`{"model":"gpt-6-luna","answers":[
				{"type":"predicate","name":"refund","probability":0.98},
				{"type":"choice","name":"route","choice":"billing","confidence":0.96,"probabilities":[{"value":"billing","probability":0.96},{"value":"support","probability":0.04}]},
				{"type":"score","name":"urgency","score":0.75,"confidence":0.75,"probabilities":[{"value":0,"label":"baixa","probability":0.25},{"value":1,"label":"alta","probability":0.75}]},
				{"type":"refusal","name":"withheld"}
			],"usage":{"input_tokens":120,"output_tokens":0}}`))
		case "/v1/systemone", "/api/alpha/decisions":
			var request struct {
				Model     string         `json:"model"`
				State     map[string]any `json:"state"`
				Questions map[string]any `json:"questions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode decision request: %v", err)
			}
			if request.State["ticket"] == nil || len(request.Questions) == 0 {
				t.Errorf("state/questions = %#v / %#v", request.State, request.Questions)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "decision_1", "model": request.Model,
				"answers": map[string]any{"refund": map[string]any{"type": "noul", "noul": 0.98}},
				"usage":   map[string]any{"input_tokens": 120, "output_tokens": 12},
			})
		default:
			t.Errorf("path inesperado: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	h := testHandler(t)
	h.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") == "Bearer test-openai-key" && (r.URL.Host != "api.openai.com" || r.URL.Scheme != "https") {
			t.Errorf("destino OpenAI incorreto: %s", r.URL)
		}
		copy := r.Clone(r.Context())
		copy.URL.Scheme = "http"
		copy.URL.Host = strings.TrimPrefix(upstream.URL, "http://")
		return upstream.Client().Do(copy)
	})}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+handlerTestToken)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	chatCatalog := call(http.MethodGet, "/v1/projects/acme/llm/providers", "")
	if chatCatalog.Code != http.StatusOK || strings.Contains(chatCatalog.Body.String(), "typesafe-jev") || strings.Contains(chatCatalog.Body.String(), "openrouter-jev") || strings.Contains(chatCatalog.Body.String(), "openai-decisions") {
		t.Fatalf("Provider de decisão apareceu no catálogo de chat: %d %s", chatCatalog.Code, chatCatalog.Body.String())
	}
	decisionCatalog := call(http.MethodGet, "/v1/projects/acme/decisions/providers", "")
	if decisionCatalog.Code != http.StatusOK || !strings.Contains(decisionCatalog.Body.String(), "typesafe-jev") || !strings.Contains(decisionCatalog.Body.String(), "openrouter-jev") || !strings.Contains(decisionCatalog.Body.String(), "openai-decisions") {
		t.Fatalf("catálogo de decisão: %d %s", decisionCatalog.Code, decisionCatalog.Body.String())
	}

	for _, test := range []struct {
		provider string
		key      string
	}{{"typesafe-jev", "test-typesafe-key"}, {"openrouter-jev", "test-openrouter-decision-key"}, {"openai-decisions", "test-openai-key"}} {
		t.Run(test.provider, func(t *testing.T) {
			loginBody, _ := json.Marshal(map[string]any{"providerId": test.provider, "profileId": "default", "apiKey": test.key})
			login := call(http.MethodPost, "/v1/projects/acme/decisions/login", string(loginBody))
			if login.Code != http.StatusOK || strings.Contains(login.Body.String(), test.key) {
				t.Fatalf("login: %d %s", login.Code, login.Body.String())
			}
			stored, err := os.ReadFile(filepath.Join(h.cfg.StateDir, "auth-profiles.json"))
			if err != nil || strings.Contains(string(stored), test.key) {
				t.Fatalf("API key nao protegida no store: %v", err)
			}

			status := call(http.MethodGet, "/v1/projects/acme/decisions/status?providerId="+test.provider, "")
			if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"authenticated":true`) {
				t.Fatalf("status: %d %s", status.Code, status.Body.String())
			}

			requestBody := `{"providerId":"` + test.provider + `","profileId":"default","state":{"ticket":"Cobrado duas vezes; solicito estorno."},"questions":{"refund":{"type":"noul","instructions":"A pessoa pede reembolso?"}}}`
			if test.provider == "openai-decisions" {
				invalid := call(http.MethodPost, "/v1/projects/acme/decisions/evaluate",
					`{"providerId":"openai-decisions","state":"texto","questions":{"route":{"type":"choice","instructions":"Rota?","criteria":{"billing":"Cobrança"}}}}`)
				if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), "ERR_DECISION_REQUEST_INVALID") {
					t.Fatalf("evaluate invalido: %d %s", invalid.Code, invalid.Body.String())
				}
				requestBody = `{"providerId":"openai-decisions","state":{"ticket":"Cobrado duas vezes"},"questions":{
					"refund":{"type":"noul","instructions":"A pessoa pede reembolso?"},
					"route":{"type":"choice","instructions":"Qual área?","criteria":{"billing":"Cobrança","support":"Suporte"}},
					"urgency":{"type":"score","instructions":"Qual a urgência?","criteria":["baixa","alta"]},
					"withheld":{"type":"noul","instructions":"Outro teste?"}
				}}`
			}
			response := call(http.MethodPost, "/v1/projects/acme/decisions/evaluate", requestBody)
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"noul":0.98`) || !strings.Contains(response.Body.String(), `"input_tokens":120`) {
				t.Fatalf("evaluate: %d %s", response.Code, response.Body.String())
			}
			if test.provider == "openai-decisions" {
				for _, want := range []string{`"model":"gpt-6-luna"`, `"choice":"billing"`, `"probabilities":{"billing":0.96,"support":0.04}`, `"score":0.75`, `"legend":["baixa","alta"]`, `"withheld":{"type":"refusal"}`} {
					if !strings.Contains(response.Body.String(), want) {
						t.Errorf("evaluate: esperado %s em %s", want, response.Body.String())
					}
				}
				isolated := call(http.MethodPost, "/v1/projects/other/decisions/evaluate", requestBody)
				if isolated.Code != http.StatusUnauthorized || !strings.Contains(isolated.Body.String(), "ERR_DECISION_AUTH_REQUIRED") {
					t.Fatalf("isolamento da credencial: %d %s", isolated.Code, isolated.Body.String())
				}
			}
		})
	}
}
