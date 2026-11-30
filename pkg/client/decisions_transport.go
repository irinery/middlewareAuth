package client

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

var errDecisionUnavailable = errors.New("transporte de decisoes indisponivel antes do envio")

func newDecisionsService(client *Client, options ClientOptions) (*DecisionsService, error) {
	service := &DecisionsService{client: client, defaultProjectID: options.ProjectID}
	if options.DecisionUnixSocket != "" && options.DecisionWebSocketURL != "" {
		return nil, decisionConfigError("configure somente um transporte primario para avaliacoes")
	}
	if path := options.DecisionUnixSocket; path != "" {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
			return nil, decisionConfigError("DecisionUnixSocket precisa ser um caminho absoluto e normalizado")
		}
		dialer := &net.Dialer{}
		transport := &http.Transport{
			MaxIdleConnsPerHost: 8,
			IdleConnTimeout:     90 * time.Second,
			DisableCompression:  true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", path)
			},
		}
		if configured, ok := client.httpClient.Transport.(*http.Transport); ok {
			transport.MaxConnsPerHost = configured.MaxConnsPerHost
			transport.MaxIdleConns = configured.MaxIdleConns
			if configured.MaxIdleConnsPerHost > 0 {
				transport.MaxIdleConnsPerHost = configured.MaxIdleConnsPerHost
			}
			if configured.IdleConnTimeout > 0 {
				transport.IdleConnTimeout = configured.IdleConnTimeout
			}
		}
		service.unix = &http.Client{Transport: transport, CheckRedirect: client.httpClient.CheckRedirect}
	}
	if value := options.DecisionWebSocketURL; value != "" {
		base, err := url.Parse(value)
		if err != nil || base.Scheme != "wss" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
			return nil, decisionConfigError("DecisionWebSocketURL precisa ser uma URL base wss sem credenciais, query ou fragmento")
		}
		fallback, _ := url.Parse(client.baseURL)
		host := fallback.Hostname()
		if fallback.Scheme != "https" && !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
			return nil, decisionConfigError("fallback de WebSocket precisa usar HTTPS ou loopback")
		}
		service.ws = &decisionWSPool{baseURL: strings.TrimRight(base.String(), "/"), entries: make(map[string]*decisionWSEntry)}
	}
	return service, nil
}

func decisionConfigError(message string) *ClientError {
	return &ClientError{Code: "ERR_DECISION_TRANSPORT_CONFIG_INVALID", Message: message}
}

// CloseConnections releases the optional decision transport connections.
// Evaluations can open new connections on subsequent calls.
func (s *DecisionsService) CloseConnections() {
	if s.unix != nil {
		s.unix.CloseIdleConnections()
	}
	if s.ws != nil {
		s.ws.close()
	}
}

func (s *DecisionsService) evaluateHTTP(ctx context.Context, transport *http.Client, endpoint string, payload []byte, canFallback bool) (*DecisionResponse, error) {
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, &ClientError{Code: "ERR_CLIENT_HTTP_FAILED", Message: "falha ao montar request"}
	}
	req.Header.Set("Authorization", "Bearer "+s.client.token())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := transport.Do(req)
	if err != nil {
		switch {
		case connected.Load():
			return nil, decisionOutcomeUnknown()
		case ctx.Err() != nil:
			return nil, decisionContextCancelled(ctx.Err())
		case canFallback && decisionDialUnavailable(err):
			return nil, errDecisionUnavailable
		default:
			return nil, &ClientError{Code: "ERR_CLIENT_HTTP_FAILED", Message: "falha na conexao HTTP de decisoes"}
		}
	}
	var result DecisionResponse
	if err := decodeResponse(resp, &result); err != nil {
		if ce, ok := err.(*ClientError); ok && ce.Code == "ERR_CLIENT_HTTP_FAILED" && decisionHTTPOutcomeUnknown(resp.StatusCode) {
			return nil, decisionOutcomeUnknown()
		}
		return nil, err
	}
	return &result, nil
}

func decisionHTTPOutcomeUnknown(status int) bool {
	return status >= 200 && status < 300 || status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func decisionDialUnavailable(err error) bool {
	var dialErr *net.OpError
	if !errors.As(err, &dialErr) || dialErr.Op != "dial" {
		return false
	}
	var dns *net.DNSError
	return errors.Is(dialErr, os.ErrNotExist) || errors.Is(dialErr, syscall.ECONNREFUSED) ||
		errors.Is(dialErr, syscall.EHOSTUNREACH) || errors.Is(dialErr, syscall.ENETUNREACH) ||
		(errors.As(dialErr, &dns) && dns.IsNotFound)
}

func decisionOutcomeUnknown() *ClientError {
	return &ClientError{Code: "ERR_DECISION_OUTCOME_UNKNOWN", Message: "o middleware pode ter recebido a avaliacao"}
}

func decisionContextCancelled(err error) *ClientError {
	return &ClientError{Code: "ERR_CONTEXT_CANCELLED", Message: err.Error()}
}
