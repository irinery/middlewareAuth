package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/irinery/middlewareAuth/internal/auth"
	"github.com/irinery/middlewareAuth/internal/decisionwire"
	"github.com/irinery/middlewareAuth/pkg/client"
)

const testDecisionPath = "/v1/projects/acme/decisions"

func decisionHandlerWithStub(t testing.TB, stub func(*http.Request, string) error) *Handler {
	t.Helper()
	h := testHandler(t)
	h.logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	h.cfg.Decisions.WebSocketEnabled = true
	h.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var input struct {
			Input string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			return nil, err
		}
		if stub != nil {
			if err := stub(r, input.Input); err != nil {
				return nil, err
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
			`{"model":"gpt-6-luna","answers":[{"name":"match","type":"predicate","probability":0.9}]}`,
		))}, nil
	})}
	if _, err := h.store.SaveProviderCredential(context.Background(), "openai-decisions", "api_key", "acme", "default", auth.StoredOAuthCredential{Access: "fixture-key", AccountID: "fixture"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.StopDecisionWebSockets)
	return h
}

func fixtureRequest(state string) client.DecisionRequest {
	return client.DecisionRequest{
		ProviderID: "openai-decisions",
		State:      state,
		Questions:  map[string]any{"match": map[string]string{"type": "noul", "instructions": "O texto confirma a entrega?"}},
	}
}

func fixtureClient(t testing.TB, base string, customize func(*client.ClientOptions)) *client.Client {
	t.Helper()
	opts := client.ClientOptions{BaseURL: base, MiddlewareToken: handlerTestToken, ProjectID: "acme"}
	if customize != nil {
		customize(&opts)
	}
	c, err := client.NewClient(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Decisions.CloseConnections)
	return c
}

func fixtureUnixServer(t testing.TB, handler http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ma-decisions-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(dir) })
	path := filepath.Join(dir, "s")
	listener, err := ListenDecisionUnix(path)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler}
	t.Cleanup(func() { _ = server.Close() })
	go func() { _ = server.Serve(listener) }()
	return path
}

func assertDecisionError(t *testing.T, err error, code string, status int) {
	t.Helper()
	var clientErr *client.ClientError
	if !errors.As(err, &clientErr) || clientErr.Code != code || clientErr.Status != status {
		t.Fatalf("esperava %s/%d, recebeu %v", code, status, err)
	}
}

func TestDecisionUnixScopeAndFallback(t *testing.T) {
	h := decisionHandlerWithStub(t, nil)
	var tcpEvaluations atomic.Int32
	tcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testDecisionPath+"/evaluate" {
			tcpEvaluations.Add(1)
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(tcp.Close)
	path := fixtureUnixServer(t, h.DecisionUnixHandler())
	c := fixtureClient(t, tcp.URL, func(o *client.ClientOptions) { o.DecisionUnixSocket = path })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := c.Decisions.Evaluate(ctx, fixtureRequest("entregue"))
	if err != nil || resp.Model != "gpt-6-luna" || tcpEvaluations.Load() != 0 {
		t.Fatalf("avaliacao sobre Unix: %#v, %v, fallback=%d", resp, err, tcpEvaluations.Load())
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "GET "+testDecisionPath+"/providers HTTP/1.0\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(conn)
	if err != nil || !strings.HasPrefix(string(raw), "HTTP/1.0 404") {
		t.Fatalf("catalogo no socket Unix: %s, %v", raw, err)
	}
	missing := fixtureClient(t, tcp.URL, func(o *client.ClientOptions) {
		o.DecisionUnixSocket = filepath.Join(filepath.Dir(path), "missing.sock")
	})
	if _, err := missing.Decisions.Evaluate(ctx, fixtureRequest("entregue")); err != nil || tcpEvaluations.Load() != 1 {
		t.Fatalf("fallback sobre TCP: %v, chamadas=%d", err, tcpEvaluations.Load())
	}
	drop := fixtureUnixServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = c.Close()
		}
	}))
	interrupted := fixtureClient(t, tcp.URL, func(o *client.ClientOptions) { o.DecisionUnixSocket = drop })
	_, err = interrupted.Decisions.Evaluate(ctx, fixtureRequest("entregue"))
	assertDecisionError(t, err, "ERR_DECISION_OUTCOME_UNKNOWN", 0)
	if tcpEvaluations.Load() != 1 {
		t.Fatal("avaliacao enviada ao Unix foi repetida pelo TCP")
	}
}

func TestDecisionWebSocketMultiplexingAndCapacity(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	h := decisionHandlerWithStub(t, func(r *http.Request, input string) error {
		if input != "lenta" {
			return nil
		}
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-r.Context().Done():
			return r.Context().Err()
		}
	})
	h.cfg.Decisions.MaxInFlightPerConnection = 2
	h.decisionSlots = make(chan struct{}, 2)
	var upgrades atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == testDecisionPath+"/ws" {
			upgrades.Add(1)
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	c := fixtureClient(t, server.URL, func(o *client.ClientOptions) {
		o.HTTPClient = server.Client()
		o.DecisionWebSocketURL = "wss" + strings.TrimPrefix(server.URL, "https")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runSlow := func() <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := c.Decisions.Evaluate(ctx, fixtureRequest("lenta"))
			done <- err
		}()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return done
	}
	first := runSlow()
	if resp, err := c.Decisions.Evaluate(ctx, fixtureRequest("rapida")); err != nil || resp.ProjectID != "acme" {
		t.Fatalf("avaliacao rapida na mesma conexao: %#v, %v", resp, err)
	}
	second := runSlow()
	_, err := c.Decisions.Evaluate(ctx, fixtureRequest("excesso"))
	assertDecisionError(t, err, "ERR_DECISION_CAPACITY_EXHAUSTED", 429)
	tcp := fixtureClient(t, server.URL, func(o *client.ClientOptions) { o.HTTPClient = server.Client() })
	_, err = tcp.Decisions.Evaluate(ctx, fixtureRequest("excesso"))
	assertDecisionError(t, err, "ERR_DECISION_CAPACITY_EXHAUSTED", 429)
	close(release)
	for _, done := range []<-chan error{first, second} {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if upgrades.Load() != 1 {
		t.Fatalf("era esperada uma conexao WebSocket, recebeu %d", upgrades.Load())
	}
}

func TestDecisionWebSocketCancellationAndRotation(t *testing.T) {
	entered := make(chan struct{})
	cancelled := make(chan struct{})
	h := decisionHandlerWithStub(t, func(r *http.Request, input string) error {
		if input != "cancelar" {
			return nil
		}
		close(entered)
		<-r.Context().Done()
		close(cancelled)
		return r.Context().Err()
	})
	server := httptest.NewTLSServer(h)
	t.Cleanup(server.Close)
	base := "wss" + strings.TrimPrefix(server.URL, "https")
	c := fixtureClient(t, server.URL, func(o *client.ClientOptions) {
		o.HTTPClient, o.DecisionWebSocketURL = server.Client(), base
	})
	ctx, end := context.WithTimeout(context.Background(), 5*time.Second)
	defer end()
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := c.Decisions.Evaluate(reqCtx, fixtureRequest("cancelar"))
		done <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	assertDecisionError(t, <-done, "ERR_DECISION_OUTCOME_UNKNOWN", 0)
	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("cancelamento não chegou ao provedor")
	}
	if _, err := c.Decisions.Evaluate(ctx, fixtureRequest("seguir")); err != nil {
		t.Fatalf("cancelamento afetou a conexao: %v", err)
	}
	raw, _, err := websocket.Dial(ctx, base+testDecisionPath+"/ws", &websocket.DialOptions{
		HTTPClient:   server.Client(),
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + handlerTestToken}},
		Subprotocols: []string{decisionwire.Subprotocol},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer raw.CloseNow()
	if _, err := c.Auth.RotateClientToken(ctx); err != nil {
		t.Fatal(err)
	}
	if err := wsjson.Write(ctx, raw, decisionwire.Request{
		Type: "evaluate", RequestID: "revoked", Payload: json.RawMessage(`{}`),
	}); err != nil {
		t.Fatal(err)
	}
	var response decisionwire.Response[client.DecisionResponse]
	if err := wsjson.Read(ctx, raw, &response); err != nil || response.RequestID != "revoked" ||
		response.Status != http.StatusUnauthorized || response.Error == nil || response.Error.Code != "ERR_MIDDLEWARE_UNAUTHORIZED" {
		t.Fatalf("sessao revogada: %#v, %v", response, err)
	}
	if _, err := c.Decisions.Evaluate(ctx, fixtureRequest("token novo")); err != nil {
		t.Fatalf("SDK nao reabriu conexao com o token novo: %v", err)
	}
}

func TestDecisionWebSocketFallbackOnlyBeforeSend(t *testing.T) {
	h := decisionHandlerWithStub(t, nil)
	var normal atomic.Int32
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		normal.Add(1)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(httpServer.Close)
	unavailable := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(unavailable.Close)
	drop := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{decisionwire.Subprotocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		_, _, _ = conn.Read(r.Context())
	}))
	t.Cleanup(drop.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	makeClient := func(server *httptest.Server, tlsClient *http.Client) *client.Client {
		return fixtureClient(t, httpServer.URL, func(o *client.ClientOptions) {
			o.HTTPClient = tlsClient
			o.DecisionWebSocketURL = "wss" + strings.TrimPrefix(server.URL, "https")
		})
	}
	if _, err := makeClient(unavailable, unavailable.Client()).Decisions.Evaluate(ctx, fixtureRequest("fallback")); err != nil {
		t.Fatal(err)
	}
	_, err := makeClient(drop, drop.Client()).Decisions.Evaluate(ctx, fixtureRequest("enviada"))
	assertDecisionError(t, err, "ERR_DECISION_OUTCOME_UNKNOWN", 0)
	_, err = makeClient(unavailable, http.DefaultClient).Decisions.Evaluate(ctx, fixtureRequest("certificado"))
	assertDecisionError(t, err, "ERR_DECISION_WEBSOCKET_CONNECT_FAILED", 0)
	if normal.Load() != 1 {
		t.Fatalf("fallback executado %d vezes", normal.Load())
	}
}

func TestDecisionWebSocketThroughLoopbackTLSProxy(t *testing.T) {
	h := decisionHandlerWithStub(t, nil)
	h.cfg.Decisions.TrustLoopbackProxy = true
	backend := httptest.NewServer(h)
	t.Cleanup(backend.Close)
	target, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	originalDirector := proxy.Director
	proxy.Director = func(r *http.Request) {
		originalDirector(r)
		r.Header.Set("X-Forwarded-Proto", "https")
	}
	frontend := httptest.NewTLSServer(proxy)
	t.Cleanup(frontend.Close)
	sdk := fixtureClient(t, frontend.URL, func(o *client.ClientOptions) {
		o.HTTPClient = frontend.Client()
		o.DecisionWebSocketURL = "wss" + strings.TrimPrefix(frontend.URL, "https")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if result, err := sdk.Decisions.Evaluate(ctx, fixtureRequest("via proxy")); err != nil || result.Model != "gpt-6-luna" {
		t.Fatalf("avaliacao WebSocket via proxy TLS: %#v, %v", result, err)
	}

	req := httptest.NewRequest(http.MethodGet, testDecisionPath+"/ws", nil)
	req.RemoteAddr = "192.0.2.1:1234"
	req.Header.Set("Authorization", "Bearer "+handlerTestToken)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ERR_DECISION_TLS_REQUIRED") {
		t.Fatalf("origem fora do loopback: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDecisionDefaultCapacityIsSharedAcrossTransports(t *testing.T) {
	entered := make(chan struct{}, 32)
	release := make(chan struct{})
	h := decisionHandlerWithStub(t, func(r *http.Request, _ string) error {
		entered <- struct{}{}
		select {
		case <-release:
			return nil
		case <-r.Context().Done():
			return r.Context().Err()
		}
	})
	tls := httptest.NewTLSServer(h)
	t.Cleanup(tls.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tcp := fixtureClient(t, tls.URL, func(o *client.ClientOptions) { o.HTTPClient = tls.Client() })
	ws := fixtureClient(t, benchmarkNoFallback, func(o *client.ClientOptions) {
		o.HTTPClient = tls.Client()
		o.DecisionWebSocketURL = "wss" + strings.TrimPrefix(tls.URL, "https")
	})
	unix := fixtureClient(t, benchmarkNoFallback, func(o *client.ClientOptions) {
		o.DecisionUnixSocket = fixtureUnixServer(t, h.DecisionUnixHandler())
	})
	done := make(chan error, 32)
	start := func(sdk *client.Client, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			go func() {
				_, err := sdk.Decisions.Evaluate(ctx, fixtureRequest("em andamento"))
				done <- err
			}()
		}
		for i := 0; i < n; i++ {
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("avaliação terminou antes de liberar a vaga: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	start(ws, 8)
	_, err := ws.Decisions.Evaluate(ctx, fixtureRequest("excede a sessão"))
	assertDecisionError(t, err, "ERR_DECISION_CAPACITY_EXHAUSTED", 429)
	start(tcp, 12)
	start(unix, 12)
	for _, sdk := range []*client.Client{tcp, unix} {
		_, err := sdk.Decisions.Evaluate(ctx, fixtureRequest("excede limite global"))
		assertDecisionError(t, err, "ERR_DECISION_CAPACITY_EXHAUSTED", 429)
	}
	close(release)
	for i := 0; i < 32; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
