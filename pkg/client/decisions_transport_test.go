package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/irinery/middlewareAuth/internal/decisionwire"
)

func TestDecisionHTTPGatewayFailureHasUnknownOutcome(t *testing.T) {
	for _, tt := range []struct {
		code int
		body string
		want string
	}{
		{502, "Bad Gateway", "ERR_DECISION_OUTCOME_UNKNOWN"},
		{503, "Service Unavailable", "ERR_DECISION_OUTCOME_UNKNOWN"},
		{504, "Gateway Timeout", "ERR_DECISION_OUTCOME_UNKNOWN"},
		{504, `{"error":{"code":"ERR_DECISION_PROVIDER_UNAVAILABLE","message":"timeout"}}`, "ERR_DECISION_PROVIDER_UNAVAILABLE"},
	} {
		t.Run(tt.want+"/"+http.StatusText(tt.code), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(tt.code)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			sdk, err := NewClient(ClientOptions{BaseURL: server.URL, ProjectID: "test", MiddlewareToken: "01234567890123456789012345678901"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = sdk.Decisions.Evaluate(context.Background(), DecisionRequest{})
			var clientErr *ClientError
			if !errors.As(err, &clientErr) || clientErr.Code != tt.want || calls.Load() != 1 {
				t.Fatalf("erro=%v, chamadas=%d", err, calls.Load())
			}
		})
	}
}

type observedDecisionWait struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *observedDecisionWait) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func TestDecisionWebSocketWaiterRetriesAfterDialCancellation(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{decisionwire.Subprotocol}})
		if err == nil {
			defer conn.CloseNow()
			_, _, _ = conn.Read(context.Background())
		}
	}))
	defer server.Close()

	token := "01234567890123456789012345678901"
	path := "/v1/projects/test/decisions"
	entry := &decisionWSEntry{token: token, ready: make(chan struct{})}
	pool := &decisionWSPool{
		baseURL: "wss" + strings.TrimPrefix(server.URL, "https"),
		entries: map[string]*decisionWSEntry{path: entry},
	}
	defer pool.close()
	sdk := &Client{middlewareToken: token, httpClient: server.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	waiter := &observedDecisionWait{Context: ctx, waiting: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		conn, err := pool.connection(waiter, path, sdk)
		if err == nil && conn == nil {
			err = errors.New("conexão ausente")
		}
		result <- err
	}()
	select {
	case <-waiter.waiting:
	case <-ctx.Done():
		t.Fatal("outra chamada não aguardou a conexão inicial")
	}
	pool.mu.Lock()
	delete(pool.entries, path)
	entry.err = decisionContextCancelled(context.Canceled)
	entry.dialCancelled = true
	close(entry.ready)
	pool.mu.Unlock()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}
