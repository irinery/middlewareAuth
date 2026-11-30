package decisionwire

import (
	"encoding/json"
	"time"

	"github.com/irinery/middlewareAuth/internal/security"
)

const (
	Subprotocol      = "middlewareauth.decisions.ws.v1"
	MaxPayload       = 1 << 20
	MaxRequestFrame  = MaxPayload + 1024
	MaxResponseFrame = (5 << 20) + 4096
	MaxRequestID     = 128
	WriteTimeout     = 5 * time.Second
)

type Request struct {
	Type      string          `json:"type"`
	RequestID string          `json:"requestId"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	TimeoutMs int64           `json:"timeoutMs,omitempty"`
}

type Response[T any] struct {
	Type      string             `json:"type"`
	RequestID string             `json:"requestId"`
	Result    *T                 `json:"result,omitempty"`
	Error     *security.AppError `json:"error,omitempty"`
	Status    int                `json:"status,omitempty"`
}
