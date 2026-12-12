//go:build !darwin && !linux

package main

import "errors"

func preparePrivatePipe(int) error { return errors.New("pipe privado indisponivel") }
