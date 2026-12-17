//go:build !windows

package proxy

import (
	"errors"
	"syscall"
)

func isConnectionRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED)
}

func isNetworkUnreachable(err error) bool {
	return errors.Is(err, syscall.ENETUNREACH)
}

func isHostUnreachable(err error) bool {
	return errors.Is(err, syscall.EHOSTUNREACH)
}
