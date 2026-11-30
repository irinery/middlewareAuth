package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/irinery/middlewareAuth/internal/auth"
	"github.com/irinery/middlewareAuth/pkg/client"
)

func TestDecisionOpenAILive(t *testing.T) {
	if os.Getenv("DECISIONS_LIVE_OPENAI") != "1" {
		t.Skip("smoke com OpenAI exige DECISIONS_LIVE_OPENAI=1")
	}
	key := os.Getenv("OPENAI_API_KEY")
	if key == "" {
		t.Fatal("OPENAI_API_KEY ausente")
	}
	h := testHandler(t)
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(entropy[:])
	var err error
	h.clientTokens, err = auth.NewClientTokenStore(h.cfg.StateDir, token)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	sdk := fixtureClient(t, server.URL, func(o *client.ClientOptions) { o.MiddlewareToken = token })
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	_, err = sdk.Decisions.Login(ctx, client.DecisionLoginRequest{ProviderID: "openai-decisions", APIKey: key})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	result, err := sdk.Decisions.Evaluate(ctx, fixtureRequest("A entrega foi confirmada pelo cliente."))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	var answers map[string]struct {
		Type string   `json:"type"`
		Noul *float64 `json:"noul"`
	}
	if err := json.Unmarshal(result.Answers, &answers); err != nil || result.Model == "" ||
		answers["match"].Type != "noul" || answers["match"].Noul == nil {
		t.Fatal("resposta OpenAI fora do contrato esperado")
	}
	t.Logf("modelo=%s latência ponta a ponta=%s", result.Model, elapsed)
}
