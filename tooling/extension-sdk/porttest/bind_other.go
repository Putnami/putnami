//go:build !unix && !windows

package porttest

import "errors"

// bindLoopback has no socket to bind on this platform.
func bindLoopback() (int, func() error, error) {
	return 0, nil, errors.ErrUnsupported
}
