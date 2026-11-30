package httpapi

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/irinery/middlewareAuth/internal/auth"
	"github.com/irinery/middlewareAuth/pkg/client"
)

const decisionLANFixturePath = "/__decision_benchmark_fixture"
const decisionLANFixtureMarker = "middlewareauth-decision-benchmark-fixture-v1"

func TestServeDecisionLANFixture(t *testing.T) {
	address := os.Getenv("DECISIONS_BENCH_LISTEN")
	if address == "" {
		t.Skip("DECISIONS_BENCH_LISTEN ausente")
	}
	token := os.Getenv("DECISIONS_BENCH_TOKEN")
	if len(token) < 32 || token == handlerTestToken || strings.TrimSpace(token) != token {
		t.Fatal("configure um token de benchmark exclusivo de pelo menos 32 caracteres")
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		t.Fatal("a fixture precisa ouvir em um IP de loopback")
	}
	handler := decisionLANFixture(t, token)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: handler}
	t.Cleanup(func() { _ = server.Close() })
	t.Logf("fixture com provedor simulado em %s", listener.Addr())
	stop := time.AfterFunc(15*time.Minute, func() { _ = server.Close() })
	defer stop.Stop()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
}

func decisionLANFixture(t testing.TB, token string) http.Handler {
	t.Helper()
	h := decisionHandlerWithStub(t, nil)
	var err error
	h.clientTokens, err = auth.NewClientTokenStore(h.cfg.StateDir, token)
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.Decisions.TrustLoopbackProxy = true
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == decisionLANFixturePath && h.authorized(r):
			_, _ = io.WriteString(w, decisionLANFixtureMarker)
		case r.Method == http.MethodGet && r.URL.Path == testDecisionPath+"/ws",
			r.Method == http.MethodPost && r.URL.Path == testDecisionPath+"/evaluate":
			h.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}

func TestDecisionLANFixtureOverTLS(t *testing.T) {
	token := "decision-lan-fixture-0123456789012345"
	server := httptest.NewTLSServer(decisionLANFixture(t, token))
	t.Cleanup(server.Close)
	confirmDecisionLANFixture(t, server.URL, token, server.Client())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, useWebSocket := range []bool{false, true} {
		sdk := fixtureClient(t, server.URL, func(o *client.ClientOptions) {
			o.MiddlewareToken = token
			o.HTTPClient = server.Client()
			if useWebSocket {
				o.BaseURL = benchmarkNoFallback
				o.DecisionWebSocketURL = "wss" + strings.TrimPrefix(server.URL, "https")
			}
		})
		res, err := sdk.Decisions.Evaluate(ctx, fixtureRequest("via fixture"))
		if err != nil || string(res.Answers) != `{"match":{"noul":0.9,"type":"noul"}}` {
			t.Fatalf("WebSocket=%v, resposta=%v, erro=%v", useWebSocket, res, err)
		}
	}
}

func BenchmarkDecisionLAN(b *testing.B) {
	base := strings.TrimRight(os.Getenv("DECISIONS_BENCH_HTTPS_URL"), "/")
	if base == "" {
		b.Skip("DECISIONS_BENCH_HTTPS_URL ausente")
	}
	address, err := url.Parse(base)
	if err != nil || address.Scheme != "https" || address.Hostname() == "" || address.User != nil ||
		address.RawQuery != "" || address.ForceQuery || address.Fragment != "" {
		b.Fatal("configure a URL HTTPS da fixture")
	}
	token := os.Getenv("DECISIONS_BENCH_TOKEN")
	if len(token) < 32 || token == handlerTestToken {
		b.Fatal("configure o token exclusivo da fixture")
	}
	confirmDecisionLANFixture(b, base, token, http.DefaultClient)
	for _, transport := range []string{"HTTPS_TCP", "WSS"} {
		for _, parallel := range []int{1, 8} {
			b.Run(transport+"/concurrency_"+strconv.Itoa(parallel), func(b *testing.B) {
				sdk := fixtureClient(b, base, func(o *client.ClientOptions) {
					o.MiddlewareToken = token
					o.HTTPClient = warmBenchmarkClient(http.DefaultClient)
					b.Cleanup(o.HTTPClient.CloseIdleConnections)
					if transport == "WSS" {
						o.BaseURL = benchmarkNoFallback
						o.DecisionWebSocketURL = "wss" + strings.TrimPrefix(base, "https")
					}
				})
				measureDecisions(b, sdk, fixtureRequest("O cliente confirmou a entrega."), parallel)
			})
		}
	}
}

func confirmDecisionLANFixture(b testing.TB, base, token string, transport *http.Client) {
	b.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+decisionLANFixturePath, nil)
	if err != nil {
		b.Fatal("não foi possível montar a verificação da fixture")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	probe := warmBenchmarkClient(transport)
	defer probe.CloseIdleConnections()
	probe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := probe.Do(req)
	if err != nil {
		b.Fatal("não foi possível alcançar a fixture HTTPS")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != decisionLANFixtureMarker {
		b.Fatal("endpoint ou token da fixture inválido")
	}
}
