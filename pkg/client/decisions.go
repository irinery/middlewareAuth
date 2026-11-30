package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/irinery/middlewareAuth/internal/decisionwire"
)

type DecisionsService struct {
	client           *Client
	defaultProjectID string
	unix             *http.Client
	ws               *decisionWSPool
}

func (s *DecisionsService) Providers(ctx context.Context, projectID, profileID string) (*DecisionProvidersResponse, error) {
	projectID = s.projectID(projectID)
	if projectID == "" {
		return nil, &ClientError{Code: "ERR_INVALID_PROJECT_ID", Message: "projectID obrigatorio"}
	}
	path := "/v1/projects/" + url.PathEscape(projectID) + "/decisions/providers"
	query := url.Values{}
	if profileID != "" {
		query.Set("profileId", profileID)
	}
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var response DecisionProvidersResponse
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, &response); err != nil {
		return nil, err
	}
	return &response, nil
}

func (s *DecisionsService) Login(ctx context.Context, request DecisionLoginRequest) (*DecisionStatus, error) {
	projectID := s.projectID(request.ProjectID)
	if projectID == "" {
		return nil, &ClientError{Code: "ERR_INVALID_PROJECT_ID", Message: "projectID obrigatorio"}
	}
	var response DecisionStatus
	if err := s.client.doJSON(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/decisions/login", request, &response); err != nil {
		return nil, err
	}
	return &response, nil
}

func (s *DecisionsService) Status(ctx context.Context, projectID, providerID, profileID string) (*DecisionStatus, error) {
	projectID = s.projectID(projectID)
	if projectID == "" {
		return nil, &ClientError{Code: "ERR_INVALID_PROJECT_ID", Message: "projectID obrigatorio"}
	}
	query := url.Values{"providerId": []string{providerID}}
	if profileID != "" {
		query.Set("profileId", profileID)
	}
	path := "/v1/projects/" + url.PathEscape(projectID) + "/decisions/status?" + query.Encode()
	var response DecisionStatus
	if err := s.client.doJSON(ctx, http.MethodGet, path, nil, &response); err != nil {
		return nil, err
	}
	return &response, nil
}

func (s *DecisionsService) Evaluate(ctx context.Context, request DecisionRequest) (*DecisionResponse, error) {
	projectID := s.projectID(request.ProjectID)
	if projectID == "" {
		return nil, &ClientError{Code: "ERR_INVALID_PROJECT_ID", Message: "projectID obrigatorio"}
	}
	if ctx == nil {
		return nil, &ClientError{Code: "ERR_CONTEXT_CANCELLED", Message: "contexto obrigatorio"}
	}
	path := "/v1/projects/" + url.PathEscape(projectID) + "/decisions"
	payload, err := json.Marshal(request)
	if err != nil {
		return nil, &ClientError{Code: "ERR_CLIENT_HTTP_FAILED", Message: "falha ao serializar payload"}
	}
	if len(payload) > decisionwire.MaxPayload {
		return nil, &ClientError{Code: "ERR_PAYLOAD_TOO_LARGE", Message: "payload excede limite", Status: http.StatusRequestEntityTooLarge}
	}
	timeout := s.client.timeout
	if configured := s.client.httpClient.Timeout; configured > 0 {
		timeout = min(configured, timeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var result *DecisionResponse
	switch {
	case s.unix != nil:
		result, err = s.evaluateHTTP(ctx, s.unix, "http://localhost"+path+"/evaluate", payload, true)
	case s.ws != nil:
		result, err = s.evaluateWebSocket(ctx, path, payload)
	default:
		err = errDecisionUnavailable
	}
	if !errors.Is(err, errDecisionUnavailable) {
		return result, err
	}
	return s.evaluateHTTP(ctx, s.client.httpClient, s.client.url(path+"/evaluate"), payload, false)
}

func (s *DecisionsService) projectID(requested string) string {
	if requested != "" {
		return requested
	}
	return s.defaultProjectID
}
