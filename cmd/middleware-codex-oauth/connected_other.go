//go:build !darwin && !linux

package main

import (
	"errors"
	"net"
)

func inheritedConnection(string) (net.Listener, error) {
	return nil, errors.New("conexao herdada indisponivel")
}
