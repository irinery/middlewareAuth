package httpapi

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/irinery/middlewareAuth/internal/config"
	"github.com/irinery/middlewareAuth/internal/decision"
	"github.com/irinery/middlewareAuth/internal/decisionwire"
	"github.com/irinery/middlewareAuth/internal/security"
)

type decisionWSSession struct {
	conn    *websocket.Conn
	ctx     context.Context
	stop    context.CancelFunc
	mu      sync.Mutex
	pending map[string]context.CancelFunc
	limit   int
	active  int
}

func (h *Handler) StopDecisionWebSockets() {
	h.stopDecisionWS()
}

func (h *Handler) handleDecisionWebSocket(w http.ResponseWriter, r *http.Request, projectID string) {
	if !h.secureDecisionWebSocket(r) {
		writeError(w, security.NewError("ERR_DECISION_TLS_REQUIRED", "WebSocket de decisoes exige TLS", http.StatusForbidden))
		return
	}
	authz := r.Header.Get("Authorization")
	token := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	if !strings.HasPrefix(authz, "Bearer ") || !h.clientTokens.Valid(token) {
		writeError(w, security.NewError("ERR_MIDDLEWARE_UNAUTHORIZED", "credencial interna invalida", http.StatusUnauthorized))
		return
	}
	var protocolOffered bool
	for _, value := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, protocol := range strings.Split(value, ",") {
			protocolOffered = protocolOffered || strings.TrimSpace(protocol) == decisionwire.Subprotocol
		}
	}
	if !protocolOffered {
		writeError(w, security.NewError("ERR_DECISION_SUBPROTOCOL_REQUIRED", "subprotocolo WebSocket de decisoes obrigatorio", http.StatusBadRequest))
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{decisionwire.Subprotocol}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(decisionwire.MaxRequestFrame)

	ctx, stop := context.WithCancel(h.decisionWSContext)
	defer stop()
	limit := h.cfg.Decisions.MaxInFlightPerConnection
	if limit == 0 {
		limit = config.DefaultDecisionInFlightPerConnection
	}
	session := &decisionWSSession{
		conn: conn, ctx: ctx, stop: stop, limit: limit,
		pending: make(map[string]context.CancelFunc),
	}
	timeout := time.Duration(h.cfg.Codex.RequestTimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	readTimeout := max(time.Duration(h.cfg.HTTP.IdleTimeoutMs)*time.Millisecond, 2*timeout)

	for {
		readCtx, cancel := context.WithTimeout(ctx, readTimeout)
		messageType, raw, err := conn.Read(readCtx)
		cancel()
		if err != nil {
			return
		}
		var req decisionwire.Request
		if messageType != websocket.MessageText || json.Unmarshal(raw, &req) != nil ||
			strings.TrimSpace(req.RequestID) == "" || len(req.RequestID) > decisionwire.MaxRequestID {
			_ = conn.Close(websocket.StatusPolicyViolation, "mensagem de decisao invalida")
			return
		}
		if req.Type == "cancel" {
			session.cancel(req.RequestID)
			continue
		}
		if session.hasPending(req.RequestID) {
			stop()
			_ = conn.Close(websocket.StatusPolicyViolation, "requestId em uso")
			return
		}
		if !h.clientTokens.Valid(token) {
			session.reply(req.RequestID, nil, security.NewError("ERR_MIDDLEWARE_UNAUTHORIZED", "credencial interna invalida", http.StatusUnauthorized))
			continue
		}
		session.start(h, projectID, req, timeout)
	}
}

func (h *Handler) secureDecisionWebSocket(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	return err == nil && h.cfg.Decisions.TrustLoopbackProxy && net.ParseIP(host).IsLoopback() &&
		r.Header.Get("X-Forwarded-Proto") == "https"
}

func (s *decisionWSSession) start(h *Handler, projectID string, req decisionwire.Request, timeout time.Duration) {
	if req.Type != "evaluate" || req.TimeoutMs < 0 {
		s.reply(req.RequestID, nil, security.NewError("ERR_DECISION_REQUEST_INVALID", "mensagem de decisao invalida", http.StatusBadRequest))
		return
	}
	if int64(len(req.Payload)) > h.decisionMaxPayload() {
		s.reply(req.RequestID, nil, security.NewError("ERR_PAYLOAD_TOO_LARGE", "payload excede limite", http.StatusRequestEntityTooLarge))
		return
	}
	var input decisionEvaluateRequest
	if err := json.Unmarshal(req.Payload, &input); err != nil {
		s.reply(req.RequestID, nil, security.NewError("ERR_INVALID_JSON", "payload invalido", http.StatusBadRequest))
		return
	}
	evaluation, err := prepareDecision(input)
	if err != nil {
		s.reply(req.RequestID, nil, err)
		return
	}
	s.mu.Lock()
	// Keep completed requests reserved until their responses are written,
	// with a separate bounded allowance for pending writes.
	if s.active >= s.limit || len(s.pending)-s.limit >= s.limit || !h.admitDecision() {
		s.mu.Unlock()
		s.reply(req.RequestID, nil, decisionCapacityError())
		return
	}
	if req.TimeoutMs > 0 && req.TimeoutMs < timeout.Milliseconds() {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	s.pending[req.RequestID] = cancel
	s.active++
	s.mu.Unlock()

	go func() {
		defer cancel()
		result, err := h.runDecision(ctx, projectID, evaluation)
		s.mu.Lock()
		s.active--
		s.pending[req.RequestID] = nil
		s.mu.Unlock()
		s.reply(req.RequestID, result, err)
		s.mu.Lock()
		delete(s.pending, req.RequestID)
		s.mu.Unlock()
	}()
}

func (s *decisionWSSession) hasPending(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, exists := s.pending[id]
	return exists
}

func (s *decisionWSSession) cancel(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancel := s.pending[id]; cancel != nil {
		cancel()
	}
}

func (s *decisionWSSession) reply(id string, result *decision.Response, err error) {
	response := decisionwire.Response[decision.Response]{Type: "result", RequestID: id, Result: result}
	if err != nil {
		response.Type = "error"
		response.Error = security.Public(err)
		response.Status = response.Error.StatusCode
	}
	ctx, cancel := context.WithTimeout(s.ctx, decisionwire.WriteTimeout)
	defer cancel()
	if err := wsjson.Write(ctx, s.conn, response); err != nil {
		s.stop()
	}
}
