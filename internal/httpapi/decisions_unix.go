package httpapi

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
)

// ListenDecisionUnix binds a new socket inside a directory controlled by the
// server user. Bind fails if the name is already occupied.
func ListenDecisionUnix(path string) (*net.UnixListener, error) {
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	owner, ok := dir.Sys().(*syscall.Stat_t)
	if !dir.IsDir() || !ok || owner.Uid != uint32(os.Geteuid()) || dir.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("o diretorio do socket de decisoes precisa pertencer ao usuario do servidor e ser privado")
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}

func (h *Handler) DecisionUnixHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.serveHTTP(w, r, true)
	})
}
