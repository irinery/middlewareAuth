package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/irinery/middlewareAuth/internal/auth"
)

func TestCredentialStatusByProjectProviderAndProfile(t *testing.T) {
	h := testHandler(t)
	h.refresher = nil // Reading status must never trigger a refresh.
	now := time.Now()
	expired := now.Add(-time.Minute).UnixMilli()
	valid := now.Add(time.Hour).UnixMilli()
	for _, item := range []struct {
		project, profile string
		expires          int64
	}{
		{"acme", "default", expired},
		{"acme", "work", valid},
		{"other", "default", valid},
	} {
		_, err := h.store.SaveAuthProfile(context.Background(), item.project, item.profile, auth.StoredOAuthCredential{
			Access: "private-access", Refresh: "private-refresh", AccountID: "acct-" + item.project + "-" + item.profile, Expires: item.expires,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, provider := range []string{"lmstudio", "anthropic", "typesafe-jev"} {
		_, err := h.store.SaveProviderCredential(context.Background(), provider, "api_key", "acme", "default", auth.StoredOAuthCredential{
			Access: "private-access", AccountID: provider,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		path                     string
		available, authenticated bool
		accountID                string
		expires                  int64
	}{
		{"acme/llm/status?providerId=openai", true, false, "acct-acme-default", expired},
		{"acme/auth/openai/status", true, false, "acct-acme-default", expired},
		{"acme/llm/status?providerId=openai&profileId=work", true, true, "acct-acme-work", valid},
		{"other/llm/status?providerId=openai", true, true, "acct-other-default", valid},
		{"acme/llm/status?providerId=openai&profileId=missing", false, false, "", 0},
		{"acme/auth/openai/status?profileId=missing", false, false, "", 0},
		{"acme/llm/status?providerId=lmstudio", true, true, "lmstudio", 0},
		{"acme/auth/lmstudio/status", true, true, "lmstudio", 0},
		{"acme/llm/status?providerId=anthropic", true, true, "anthropic", 0},
		{"acme/llm/status?providerId=openrouter", false, false, "", 0},
		{"acme/decisions/status?providerId=typesafe-jev", true, true, "typesafe-jev", 0},
		{"other/decisions/status?providerId=typesafe-jev", false, false, "", 0},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/projects/"+tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+handlerTestToken)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || stringsContainAny(rec.Body.String(), "private-access", "private-refresh") {
				t.Fatalf("unexpected response: %d %s", rec.Code, rec.Body.String())
			}
			var status struct {
				Available, Authenticated *bool
				AccountID                string
				Expires                  int64
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
				t.Fatal(err)
			}
			if status.Available == nil || *status.Available != tc.available ||
				status.Authenticated == nil || *status.Authenticated != tc.authenticated ||
				status.AccountID != tc.accountID || status.Expires != tc.expires {
				t.Fatalf("unexpected status: %s", rec.Body.String())
			}
		})
	}
}

func TestRefreshReturnsCredentialStatus(t *testing.T) {
	h := testHandler(t)
	for _, path := range []string{"llm/refresh", "auth/openai/refresh"} {
		req := httptest.NewRequest(http.MethodPost, "/v1/projects/acme/"+path, bytes.NewBufferString(`{"providerId":"openai"}`))
		req.Header.Set("Authorization", "Bearer "+handlerTestToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var status map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || status["available"] != true || status["authenticated"] != true {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestLocalCredentialStatus(t *testing.T) {
	const now = 1700000000000
	for _, tc := range []struct {
		provider, access string
		expires          int64
		authenticated    bool
	}{
		{providerOpenAI, "token", now, false},
		{providerOpenAI, "token", now + 1, true},
		{providerOpenAI, "token", 0, false},
		{providerOpenAI, "  ", now + 1, false},
		{providerOpenRouter, "key", 0, true},
		{providerLMStudio, "key", now - 1, false},
	} {
		cred := &auth.StoredOAuthCredential{Access: tc.access, Expires: tc.expires}
		got := localCredentialStatus(cred, tc.provider, now)
		if !got.Available || got.Authenticated != tc.authenticated {
			t.Errorf("%s expires=%d: %+v", tc.provider, tc.expires, got)
		}
	}
}
