package siwc

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/irinery/middlewareAuth/internal/auth"
	"github.com/irinery/middlewareAuth/internal/oauth"
	"github.com/irinery/middlewareAuth/internal/security"
)

const (
	CallbackPath = "/v1/auth/chatgpt/callback"
	issuer       = "https://auth.openai.com"
	resource     = "https://api.openai.com/v1"
	planScope    = "chatgpt.tokens.use.direct"
	providerID   = "chatgpt-plan"
	projectID    = "chat-compat"
	profileID    = "default"
)

type Session struct {
	mu       sync.Mutex
	store    auth.ProfileStore
	client   *http.Client
	stateDir string
	callback string
	pending  *login
}

type login struct {
	state, nonce, verifier, clientID, subject string
	expires                                   time.Time
}

type tokens struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	IDToken   string `json:"id_token"`
	Type      string `json:"token_type"`
	Scope     string `json:"scope"`
	ExpiresIn int64  `json:"expires_in"`
}

func New(store auth.ProfileStore, client *http.Client, stateDir string, port int) *Session {
	safeClient := *client
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Session{store: store, client: &safeClient, stateDir: stateDir,
		callback: fmt.Sprintf("http://127.0.0.1:%d%s", port, CallbackPath)}
}

func (s *Session) Begin(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	host, err := s.hostID()
	if err != nil {
		return "", err
	}
	state, err := oauth.GenerateState()
	if err != nil {
		return "", err
	}
	nonce, err := oauth.GenerateState()
	if err != nil {
		return "", err
	}
	verifier, err := oauth.GenerateVerifier()
	if err != nil {
		return "", err
	}
	pending := &login{state: state, nonce: nonce, verifier: verifier, expires: time.Now().Add(10 * time.Minute)}
	q := url.Values{
		"client_id": {"dynamic_agent_client"}, "agent_name_hint": {"middlewareAuth Text Cleanup"},
		"ext_agent_host_id": {host}, "response_type": {"code"}, "redirect_uri": {s.callback},
		"scope": {"openid profile email offline_access resource.invoke " + planScope}, "resource": {resource},
		"state": {state}, "nonce": {nonce}, "code_challenge_method": {"S256"}, "code_challenge": {oauth.ChallengeS256(verifier)},
	}
	saved, err := s.store.LoadProviderCredential(ctx, providerID, projectID, profileID)
	if err == nil {
		pending.clientID, pending.subject = saved.OAuthClientID, saved.AccountID
		q.Set("client_id", saved.OAuthClientID)
		q.Del("agent_name_hint")
	} else if security.Code(err) != "ERR_AUTH_PROFILE_NOT_FOUND" {
		return "", err
	}
	s.pending = pending
	return issuer + "/api/accounts/authorize?" + q.Encode(), nil
}

func (s *Session) Finish(ctx context.Context, q url.Values) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.pending
	if p == nil || time.Now().After(p.expires) || subtle.ConstantTimeCompare([]byte(p.state), []byte(q.Get("state"))) != 1 {
		return security.NewError("ERR_SIWC_STATE", "sessao de login invalida ou expirada", http.StatusBadRequest)
	}
	s.pending = nil
	code, clientID := q.Get("code"), q.Get("client_id")
	if q.Get("error") != "" || code == "" {
		return security.NewError("ERR_SIWC_DENIED", "login ou uso do plano nao autorizado", http.StatusForbidden)
	}
	if p.clientID != "" {
		if clientID != "" && clientID != p.clientID {
			return security.NewError("ERR_SIWC_CLIENT", "registro do ChatGPT nao corresponde ao login", http.StatusBadRequest)
		}
		clientID = p.clientID
	}
	if !strings.HasPrefix(clientID, "oaiapp_") || len(clientID) > 256 {
		return security.NewError("ERR_SIWC_CLIENT", "registro do ChatGPT ausente ou invalido", http.StatusBadRequest)
	}

	t, err := s.exchange(ctx, clientID, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {p.verifier}, "redirect_uri": {s.callback},
	})
	if err != nil {
		return err
	}
	identity, err := s.identity(ctx, clientID, t.IDToken)
	if err != nil || identity.Nonce != p.nonce || identity.Subject == "" ||
		(p.subject != "" && identity.Subject != p.subject) || !supportsPlan(t.Scope) {
		return security.NewError("ERR_SIWC_IDENTITY", "identidade ou permissao do plano nao confirmada", http.StatusForbidden)
	}
	var claims struct {
		Email string `json:"email"`
	}
	if err := identity.Claims(&claims); err != nil {
		return security.NewError("ERR_SIWC_IDENTITY", "identidade do ChatGPT invalida", http.StatusForbidden)
	}
	c := auth.StoredOAuthCredential{AccountID: identity.Subject, Email: claims.Email, OAuthClientID: clientID}
	return s.save(ctx, c, t)
}

func (s *Session) Access(ctx context.Context) (string, error) {
	return s.access(ctx, "")
}

// RenewRejected reuses a token refreshed by another request, or renews once.
func (s *Session) RenewRejected(ctx context.Context, rejected string) (string, error) {
	return s.access(ctx, rejected)
}

func (s *Session) access(ctx context.Context, rejected string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	c, err := s.store.LoadProviderCredential(ctx, providerID, projectID, profileID)
	if err != nil && security.Code(err) != "ERR_AUTH_PROFILE_NOT_FOUND" {
		return "", err
	}
	if c == nil || !supportsPlan(c.Scopes) {
		return "", security.NewError("ERR_SIWC_LOGIN_REQUIRED", "autorize o uso do plano ChatGPT no middleware", http.StatusUnauthorized)
	}
	if c.Access != rejected && c.Expires > time.Now().Add(time.Minute).UnixMilli() {
		return c.Access, nil
	}
	t, err := s.exchange(ctx, c.OAuthClientID, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {c.Refresh},
	})
	if err != nil {
		return "", err
	}
	if t.Scope != "" && !supportsPlan(t.Scope) {
		return "", security.NewError("ERR_SIWC_LOGIN_REQUIRED", "uso do plano ChatGPT precisa ser autorizado novamente", http.StatusUnauthorized)
	}
	if t.IDToken != "" {
		identity, err := s.identity(ctx, c.OAuthClientID, t.IDToken)
		if err != nil || identity.Subject != c.AccountID {
			return "", security.NewError("ERR_SIWC_IDENTITY", "identidade do ChatGPT nao confirmada", http.StatusForbidden)
		}
	}
	if err := s.save(ctx, *c, t); err != nil {
		return "", err
	}
	return t.Access, nil
}

func (s *Session) identity(ctx context.Context, clientID, raw string) (*oidc.IDToken, error) {
	ctx = oidc.ClientContext(ctx, s.client)
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, err
	}
	return provider.Verifier(&oidc.Config{ClientID: clientID}).Verify(ctx, raw)
}

func supportsPlan(scope string) bool {
	for _, value := range strings.Fields(scope) {
		if value == planScope {
			return true
		}
	}
	return false
}

func (s *Session) exchange(ctx context.Context, clientID string, form url.Values) (tokens, error) {
	form.Set("client_id", clientID)
	form.Set("resource", resource)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, issuer+"/api/accounts/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return tokens{}, security.NewError("ERR_SIWC_TOKEN", "servico de login indisponivel", http.StatusBadGateway)
	}
	defer resp.Body.Close()
	body := io.LimitReader(resp.Body, 128<<10)
	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(body).Decode(&failure)
		switch failure.Error {
		case "invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired",
			"refresh_token_invalidated", "refresh_token_reused", "access_denied":
			return tokens{}, security.NewError("ERR_SIWC_LOGIN_REQUIRED", "ChatGPT recusou a sessao; refaca o login", http.StatusUnauthorized)
		case "invalid_client":
			return tokens{}, security.NewError("ERR_SIWC_CLIENT", "ChatGPT recusou o registro OAuth do cliente", http.StatusBadGateway)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			return tokens{}, security.NewError("ERR_CLOUD_RATE_LIMITED", "limite do servico de login atingido", http.StatusTooManyRequests)
		}
		return tokens{}, security.NewError("ERR_SIWC_TOKEN", "servico de login indisponivel ou recusou a renovacao", http.StatusBadGateway)
	}
	var t tokens
	if json.NewDecoder(body).Decode(&t) != nil ||
		t.Access == "" || t.ExpiresIn < 1 || t.ExpiresIn > 86400 || !strings.EqualFold(t.Type, "Bearer") {
		return tokens{}, security.NewError("ERR_SIWC_TOKEN", "resposta de autenticacao invalida", http.StatusBadGateway)
	}
	return t, nil
}

func (s *Session) save(ctx context.Context, c auth.StoredOAuthCredential, t tokens) error {
	c.Access, c.Expires = t.Access, time.Now().Add(time.Duration(t.ExpiresIn)*time.Second).UnixMilli()
	if t.Refresh != "" {
		c.Refresh = t.Refresh
	}
	if t.IDToken != "" {
		c.IDToken = t.IDToken
	}
	if t.Scope != "" {
		c.Scopes = t.Scope
	}
	_, err := s.store.SaveProviderCredential(ctx, providerID, "oauth", projectID, profileID, c)
	return err
}

func (s *Session) hostID() (string, error) {
	path := filepath.Join(s.stateDir, "chatgpt-plan-host-id")
	data, err := os.ReadFile(path)
	if err == nil {
		return strings.TrimSpace(string(data)), nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	id := fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.WriteString(f, id+"\n")
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	return id, closeErr
}
