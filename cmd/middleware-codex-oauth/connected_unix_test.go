//go:build darwin || linux

package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestInheritedConnectionValidation(t *testing.T) {
	for _, v := range []string{"", "2", "invalid"} {
		if _, err := inheritedConnection(v); err == nil {
			t.Fatalf("accepted %q", v)
		}
	}
	for _, typ := range []int{syscall.SOCK_DGRAM, syscall.SOCK_STREAM} {
		fds, err := privateSocketpair(typ)
		if err != nil {
			t.Fatal(err)
		}
		l, err := inheritedConnection(strconv.Itoa(fds[0]))
		if typ == syscall.SOCK_DGRAM && err == nil {
			l.Close()
			syscall.Close(fds[1])
			t.Fatal("accepted datagram")
		}
		if typ == syscall.SOCK_STREAM && err != nil {
			t.Fatalf("connected stream: %v", err)
		}
		if l != nil {
			l.Close()
		}
		syscall.Close(fds[1])
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	f, err := tcp.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	if l, err := inheritedConnection(strconv.Itoa(int(f.Fd()))); err == nil {
		l.Close()
		t.Fatal("accepted TCP listener")
	}
}

func TestMiddlewarePrivateConnection(t *testing.T) {
	fds, err := privateSocketpair(syscall.SOCK_STREAM)
	if err != nil {
		t.Fatal(err)
	}
	parent := os.NewFile(uintptr(fds[0]), "parent")
	defer parent.Close()
	child := os.NewFile(uintptr(fds[1]), "child")
	conn, err := net.FileConn(parent)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestMiddlewareChild$")
	dir, err := os.MkdirTemp("", "middleware-private-child-")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Dir = dir
	cmd.ExtraFiles = []*os.File{child}
	cmd.Env = []string{"NH_TEST_CHILD=1", "MIDDLEWARE_INHERITED_CONNECTION_FD=3", "MIDDLEWARE_STATE_DIR=" + dir + "/state", "MIDDLEWARE_SECRET_KEY=fixture-encryption-key-32-characters-long", "MIDDLEWARE_CLIENT_TOKEN=fixture-client-token-32-characters-long", "MIDDLEWARE_REDACT_LOGS=true"}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	child.Close()
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprint(conn, "GET /healthz HTTP/1.1\r\nHost: private\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status %d", resp.StatusCode)
	}
}

// The real command is built into a retained temporary directory so the test
// does not remove artifacts or runtime state. Credentials are built-in test
// fixtures and never passed in argv or the child environment.
func TestPrivateConnectionRealCommand(t *testing.T) {
	dir, err := os.MkdirTemp("", "middleware-private-process-")
	if err != nil {
		t.Fatal(err)
	}
	bin := dir + "/middleware"
	build := exec.Command("go", "build", "-work", "-o", bin, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, output)
	}
	for _, tc := range []struct{ path, authorization string }{
		{"/healthz", ""},
		{"/v1/projects/test/llm/providers", "Bearer dev-middleware-token-for-tests-only"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			fds, err := privateSocketpair(syscall.SOCK_STREAM)
			if err != nil {
				t.Fatal(err)
			}
			parent := os.NewFile(uintptr(fds[0]), "parent")
			defer parent.Close()
			child := os.NewFile(uintptr(fds[1]), "child")
			conn, err := net.FileConn(parent)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			cmd := exec.Command(bin)
			cmd.Dir = dir
			cmd.ExtraFiles = []*os.File{child}
			cmd.Env = []string{"NODE_ENV=test", "MIDDLEWARE_INHERITED_CONNECTION_FD=3", "MIDDLEWARE_STATE_DIR=" + dir + "/state"}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			child.Close()
			waited := false
			defer func() {
				if !waited {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequest(http.MethodGet, "http://private"+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			req.Close = true
			if err := req.Write(conn); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status %d", resp.StatusCode)
			}
			_ = resp.Body.Close()
			_ = conn.Close()
			_ = parent.Close()
			done := make(chan error, 1)
			waited = true
			go func() { done <- cmd.Wait() }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("process did not exit cleanly: %v", err)
				}
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-done
				t.Fatal("process did not exit after the connection closed")
			}
		})
	}
}

func privateSocketpair(typ int) ([2]int, error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, typ, 0)
	if err == nil {
		syscall.CloseOnExec(fds[0])
		syscall.CloseOnExec(fds[1])
	}
	return fds, err
}
