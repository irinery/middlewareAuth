//go:build darwin || linux

package main

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPrivateClientToken(t *testing.T) {
	valid := strings.Repeat("x", 32)
	tests := []struct {
		name, token string
		mutate      func(map[string]string)
		ok          bool
	}{
		{"valid", valid, nil, true},
		{"short", "short", nil, false},
		{"padding only", strings.Repeat("=", 32), nil, false},
		{"padding inside", valid + "=a", nil, false},
		{"padded token", valid + "==", nil, true},
		{"too long", strings.Repeat("x", 2049), nil, false},
		{"newline", valid + "\n", nil, false},
		{"border space", " " + valid, nil, false},
		{"invalid utf8", valid + "\xff", nil, false},
		{"nul", valid + "\x00", nil, false},
		{"tab", valid + "\t", nil, false},
		{"embedded space", valid + " x", nil, false},
		{"missing socket", valid, func(m map[string]string) { delete(m, "MIDDLEWARE_INHERITED_CONNECTION_FD") }, false},
		{"env conflict", valid, func(m map[string]string) { m["MIDDLEWARE_CLIENT_TOKEN"] = "" }, false},
		{"listener conflict", valid, func(m map[string]string) { m["MIDDLEWARE_INHERITED_LISTENER_FD"] = "5" }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			// Pipe capacity exceeds this bounded test input.
			if _, err = w.WriteString(tc.token); err != nil {
				t.Fatal(err)
			}
			w.Close()
			env := map[string]string{"MIDDLEWARE_INHERITED_CONNECTION_FD": "999", "MIDDLEWARE_INHERITED_CLIENT_TOKEN_FD": strconv.Itoa(int(r.Fd()))}
			if tc.mutate != nil {
				tc.mutate(env)
			}
			err = loadPrivateClientToken(env)
			r.Close()
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected result: %v", err)
			}
			if tc.ok && env["MIDDLEWARE_CLIENT_TOKEN"] != tc.token {
				t.Fatal("token mismatch")
			}
			if !tc.ok && err != nil && strings.Contains(err.Error(), tc.token) {
				t.Fatal("error disclosed token")
			}
		})
	}
	env := map[string]string{"MIDDLEWARE_INHERITED_CONNECTION_FD": "3", "MIDDLEWARE_INHERITED_CLIENT_TOKEN_FD": "3"}
	if loadPrivateClientToken(env) == nil {
		t.Fatal("aliased descriptors accepted")
	}
	if err := loadPrivateClientToken(map[string]string{}); err != nil {
		t.Fatal("legacy changed")
	}
}

func TestPrivateClientTokenDeadline(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := w.WriteString(strings.Repeat("x", 32)); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"MIDDLEWARE_INHERITED_CONNECTION_FD": "999", "MIDDLEWARE_INHERITED_CLIENT_TOKEN_FD": strconv.Itoa(int(r.Fd()))}
	started := time.Now()
	if loadPrivateClientTokenWithin(env, 30*time.Millisecond) == nil {
		t.Fatal("unclosed pipe accepted")
	}
	if time.Since(started) > time.Second {
		t.Fatal("read did not respect deadline")
	}
	if _, ok := env["MIDDLEWARE_CLIENT_TOKEN"]; ok {
		t.Fatal("partial token accepted")
	}
}
