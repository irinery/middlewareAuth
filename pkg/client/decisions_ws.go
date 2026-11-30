package client

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/irinery/middlewareAuth/internal/decisionwire"
)

type decisionWSPool struct {
	baseURL string
	mu      sync.Mutex
	entries map[string]*decisionWSEntry
}

type decisionWSEntry struct {
	token         string
	ready         chan struct{}
	conn          *decisionWSClient
	err           error
	dialCancelled bool
}

type decisionWSClient struct {
	conn   *websocket.Conn
	writes chan *decisionWSWrite
	done   chan struct{}

	mu      sync.Mutex
	nextID  uint64
	retired bool
	pending map[string]chan decisionwire.Response[DecisionResponse]
}

type decisionWSWrite struct {
	message decisionwire.Request
	started atomic.Uint32
	result  chan error
}

const (
	wsWritePending uint32 = iota
	wsWriteStarted
	wsWriteAbandoned
)

func (s *DecisionsService) evaluateWebSocket(ctx context.Context, path string, payload []byte) (*DecisionResponse, error) {
	ws, err := s.ws.connection(ctx, path, s.client)
	if err != nil {
		return nil, err
	}
	id, messages, ok := ws.reserve()
	if !ok {
		return nil, errDecisionUnavailable
	}
	defer ws.release(id)
	deadline, _ := ctx.Deadline()
	request := decisionwire.Request{
		Type: "evaluate", RequestID: id, Payload: payload,
		TimeoutMs: max(1, time.Until(deadline).Milliseconds()),
	}
	started, err := ws.send(ctx, request)
	if err != nil {
		if started {
			if ctx.Err() != nil {
				go ws.cancel(id)
			}
			return nil, decisionOutcomeUnknown()
		}
		if ctx.Err() != nil {
			return nil, decisionContextCancelled(ctx.Err())
		}
		return nil, errDecisionUnavailable
	}

	select {
	case result := <-messages:
		return decodeDecisionWS(result)
	case <-ws.done:
		select {
		case result := <-messages:
			return decodeDecisionWS(result)
		default:
			return nil, decisionOutcomeUnknown()
		}
	case <-ctx.Done():
		select {
		case result := <-messages:
			return decodeDecisionWS(result)
		default:
			go ws.cancel(id)
			return nil, decisionOutcomeUnknown()
		}
	}
}

func decodeDecisionWS(message decisionwire.Response[DecisionResponse]) (*DecisionResponse, error) {
	switch {
	case message.Type == "result" && message.Result != nil:
		return message.Result, nil
	case message.Type == "error" && message.Error != nil && message.Error.Code != "":
		return nil, &ClientError{Code: message.Error.Code, Message: message.Error.Message, Status: message.Status}
	default:
		return nil, decisionOutcomeUnknown()
	}
}

func (p *decisionWSPool) connection(ctx context.Context, path string, client *Client) (*decisionWSClient, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, decisionContextCancelled(err)
		}
		token := client.token()
		p.mu.Lock()
		existing := p.entries[path]
		if existing == nil || existing.token != token {
			entry := &decisionWSEntry{token: token, ready: make(chan struct{})}
			p.entries[path] = entry
			p.mu.Unlock()
			return p.connect(ctx, path, client, entry, existing)
		}
		p.mu.Unlock()
		select {
		case <-existing.ready:
			if existing.dialCancelled {
				continue
			}
			return existing.conn, existing.err
		case <-ctx.Done():
			return nil, decisionContextCancelled(ctx.Err())
		}
	}
}

func (p *decisionWSPool) connect(ctx context.Context, path string, client *Client, entry, existing *decisionWSEntry) (*decisionWSClient, error) {
	if existing != nil {
		select {
		case <-existing.ready:
			if existing.conn != nil {
				existing.conn.retire()
			}
		default:
			// The dial finishing on that entry sees that it was superseded.
		}
	}

	conn, err := dialDecisionWebSocket(ctx, p.baseURL+path+"/ws", entry.token, client.httpClient)
	p.mu.Lock()
	switch {
	case err != nil:
		entry.err = err
		entry.dialCancelled = ctx.Err() != nil
		if p.entries[path] == entry {
			delete(p.entries, path)
		}
	case p.entries[path] != entry:
		_ = conn.CloseNow()
		entry.err = errDecisionUnavailable
	default:
		entry.conn = &decisionWSClient{
			conn: conn, writes: make(chan *decisionWSWrite), done: make(chan struct{}),
			pending: make(map[string]chan decisionwire.Response[DecisionResponse]),
		}
		go entry.conn.write()
		go entry.conn.read(func() {
			p.mu.Lock()
			if p.entries[path] == entry {
				delete(p.entries, path)
			}
			p.mu.Unlock()
		})
	}
	close(entry.ready)
	p.mu.Unlock()
	return entry.conn, entry.err
}

func (p *decisionWSPool) close() {
	p.mu.Lock()
	entries := p.entries
	p.entries = make(map[string]*decisionWSEntry)
	p.mu.Unlock()
	for _, entry := range entries {
		select {
		case <-entry.ready:
			if entry.conn != nil {
				_ = entry.conn.conn.CloseNow()
			}
		default:
			// A dial completing after close releases its connection.
		}
	}
}

func dialDecisionWebSocket(ctx context.Context, address, token string, client *http.Client) (*websocket.Conn, error) {
	conn, resp, err := websocket.Dial(ctx, address, &websocket.DialOptions{
		HTTPClient:   client,
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + token}},
		Subprotocols: []string{decisionwire.Subprotocol},
	})
	if err != nil {
		if ctx.Err() != nil {
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			return nil, decisionContextCancelled(ctx.Err())
		}
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusNotFound, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
				_ = resp.Body.Close()
				return nil, errDecisionUnavailable
			}
			if resp.StatusCode < 200 || resp.StatusCode > 299 {
				return nil, decodeResponse(resp, nil)
			}
			_ = resp.Body.Close()
		}
		if decisionDialUnavailable(err) {
			return nil, errDecisionUnavailable
		}
		return nil, &ClientError{Code: "ERR_DECISION_WEBSOCKET_CONNECT_FAILED", Message: "falha na abertura do WebSocket de decisoes"}
	}
	if conn.Subprotocol() != decisionwire.Subprotocol {
		_ = conn.CloseNow()
		return nil, &ClientError{Code: "ERR_DECISION_WEBSOCKET_CONNECT_FAILED", Message: "subprotocolo WebSocket de decisoes invalido"}
	}
	conn.SetReadLimit(decisionwire.MaxResponseFrame)
	return conn, nil
}

func (s *decisionWSClient) reserve() (string, <-chan decisionwire.Response[DecisionResponse], bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired {
		return "", nil, false
	}
	select {
	case <-s.done:
		return "", nil, false
	default:
	}
	s.nextID++
	id := strconv.FormatUint(s.nextID, 10)
	response := make(chan decisionwire.Response[DecisionResponse], 1)
	s.pending[id] = response
	return id, response, true
}

func (s *decisionWSClient) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pending, id)
	if s.retired && len(s.pending) == 0 {
		_ = s.conn.CloseNow()
	}
}

func (s *decisionWSClient) retire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.retired = true
	if len(s.pending) == 0 {
		_ = s.conn.CloseNow()
	}
}

func (s *decisionWSClient) read(onClose func()) {
	defer func() {
		close(s.done)
		_ = s.conn.CloseNow()
		onClose()
	}()
	for {
		var message decisionwire.Response[DecisionResponse]
		if err := wsjson.Read(context.Background(), s.conn, &message); err != nil {
			return
		}
		s.mu.Lock()
		if pending := s.pending[message.RequestID]; pending != nil {
			select {
			case pending <- message:
			default:
			}
		}
		s.mu.Unlock()
	}
}

func (s *decisionWSClient) send(ctx context.Context, message decisionwire.Request) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	write := &decisionWSWrite{message: message, result: make(chan error, 1)}
	select {
	case s.writes <- write:
	case <-s.done:
		return false, errDecisionUnavailable
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select {
	case err := <-write.result:
		return true, err
	case <-s.done:
		return !write.started.CompareAndSwap(wsWritePending, wsWriteAbandoned), errDecisionUnavailable
	case <-ctx.Done():
		return !write.started.CompareAndSwap(wsWritePending, wsWriteAbandoned), ctx.Err()
	}
}

func (s *decisionWSClient) write() {
	for {
		select {
		case <-s.done:
			return
		case write := <-s.writes:
			if !write.started.CompareAndSwap(wsWritePending, wsWriteStarted) {
				continue
			}
			// One caller's deadline must not interrupt another call's connection.
			ctx, cancel := context.WithTimeout(context.Background(), decisionwire.WriteTimeout)
			err := wsjson.Write(ctx, s.conn, write.message)
			cancel()
			write.result <- err
			if err != nil {
				_ = s.conn.CloseNow()
				return
			}
		}
	}
}

func (s *decisionWSClient) cancel(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), decisionwire.WriteTimeout)
	defer cancel()
	_, _ = s.send(ctx, decisionwire.Request{Type: "cancel", RequestID: id})
}
