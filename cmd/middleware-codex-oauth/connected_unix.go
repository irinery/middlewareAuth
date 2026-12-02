//go:build darwin || linux

package main

import (
	"errors"
	"net"
	"os"
	"strconv"
	"sync"
	"syscall"
)

// inheritedConnection admits exactly one already-connected Unix stream.
func inheritedConnection(value string) (net.Listener, error) {
	fd, err := strconv.Atoi(value)
	if err != nil || fd < 3 {
		return nil, errors.New("descritor de conexao invalido")
	}
	f := os.NewFile(uintptr(fd), "inherited-connection")
	if f == nil {
		return nil, errors.New("conexao herdada indisponivel")
	}
	defer f.Close()
	typ, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TYPE)
	if err != nil || typ != syscall.SOCK_STREAM {
		return nil, errors.New("conexao herdada invalida")
	}
	local, err := syscall.Getsockname(fd)
	if err != nil {
		return nil, errors.New("conexao herdada invalida")
	}
	if _, ok := local.(*syscall.SockaddrUnix); !ok {
		return nil, errors.New("conexao herdada invalida")
	}
	peer, err := syscall.Getpeername(fd)
	if err != nil {
		return nil, errors.New("conexao herdada nao conectada")
	}
	if _, ok := peer.(*syscall.SockaddrUnix); !ok {
		return nil, errors.New("conexao herdada invalida")
	}
	conn, err := net.FileConn(f)
	if err != nil {
		return nil, errors.New("conexao herdada indisponivel")
	}
	return &singleListener{conn: conn, done: make(chan struct{})}, nil
}

type singleListener struct {
	mu   sync.Mutex
	conn net.Conn
	done chan struct{}
	once sync.Once
}

func (l *singleListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	if l.conn != nil {
		c := l.conn
		l.conn = nil
		l.mu.Unlock()
		return &observedConn{Conn: c, done: l.Close}, nil
	}
	l.mu.Unlock()
	<-l.done
	return nil, net.ErrClosed
}
func (l *singleListener) Close() error {
	l.once.Do(func() {
		close(l.done)
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.conn != nil {
			_ = l.conn.Close()
			l.conn = nil
		}
	})
	return nil
}
func (l *singleListener) Addr() net.Addr { return &net.UnixAddr{Name: "inherited", Net: "unix"} }

type observedConn struct {
	net.Conn
	done func() error
}

func (c *observedConn) Close() error { err := c.Conn.Close(); _ = c.done(); return err }
