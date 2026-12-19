//go:build !linux && !darwin

package ctl

import "io"

func terminalOutput(io.Writer) bool { return false }
