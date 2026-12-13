package main

import (
	"errors"
	"io"
	"os"
	"regexp"
	"strconv"
	"time"
)

var managedBearer = regexp.MustCompile(`^[-A-Za-z0-9._~+/]+=*$`)

// loadPrivateClientToken is used only by the managed connected-socket host.
// The environment carries descriptor numbers, never the credential itself.
func loadPrivateClientToken(env map[string]string) error {
	return loadPrivateClientTokenWithin(env, 5*time.Second)
}

func loadPrivateClientTokenWithin(env map[string]string, timeout time.Duration) error {
	value, present := env["MIDDLEWARE_INHERITED_CLIENT_TOKEN_FD"]
	if !present {
		return nil
	}
	fail := errors.New("credencial privada herdada invalida")
	connected, ok := env["MIDDLEWARE_INHERITED_CONNECTION_FD"]
	if !ok || connected == "" {
		return fail
	}
	if _, ok := env["MIDDLEWARE_INHERITED_LISTENER_FD"]; ok {
		return fail
	}
	if _, ok := env["MIDDLEWARE_CLIENT_TOKEN"]; ok {
		return fail
	}
	socketFD, err := strconv.Atoi(connected)
	if err != nil || socketFD < 3 || strconv.Itoa(socketFD) != connected {
		return fail
	}
	fd, err := strconv.Atoi(value)
	if err != nil || fd < 3 || strconv.Itoa(fd) != value || fd == socketFD {
		return fail
	}
	if err := preparePrivatePipe(fd); err != nil {
		return fail
	}
	f := os.NewFile(uintptr(fd), "private-client-token")
	if f == nil {
		return fail
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		return fail
	}
	if timeout <= 0 || timeout > 5*time.Second {
		return fail
	}
	if err := f.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return fail
	}
	raw, err := io.ReadAll(io.LimitReader(f, 2049))
	if err != nil || len(raw) < 32 || len(raw) > 2048 {
		return fail
	}
	if !managedBearer.Match(raw) {
		return fail
	}
	env["MIDDLEWARE_CLIENT_TOKEN"] = string(raw)
	return nil
}
