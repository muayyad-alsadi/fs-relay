package main

import (
	"context"
	"errors"
	"syscall"
	"testing"

	"fs-relay/internal/wire"
)

func TestToErrnoWireCodes(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want syscall.Errno
	}{
		{"nil", nil, 0},
		{"zero code", &wire.Error{Code: 0}, syscall.EIO},
		{"not a wire error", errors.New("boom"), syscall.EIO},
		{"canceled", context.Canceled, syscall.EINTR},
		{"ENOENT", &wire.Error{Code: 2}, syscall.ENOENT},
		{"EAGAIN", &wire.Error{Code: 11}, syscall.EAGAIN},
		{"EDEADLK", &wire.Error{Code: 35}, syscall.EDEADLK},
		{"ENAMETOOLONG", &wire.Error{Code: 36}, syscall.ENAMETOOLONG},
		{"ENOLCK", &wire.Error{Code: 37}, syscall.ENOLCK},
		{"ENOSYS", &wire.Error{Code: 38}, syscall.ENOSYS},
		{"ENOTEMPTY", &wire.Error{Code: 39}, syscall.ENOTEMPTY},
		{"ELOOP", &wire.Error{Code: 40}, syscall.ELOOP},
		{"ENOTSUP", &wire.Error{Code: 95}, syscall.ENOTSUP},
		{"ETIMEDOUT", &wire.Error{Code: 110}, syscall.ETIMEDOUT},
		{"ESTALE", &wire.Error{Code: 116}, syscall.ESTALE},
		{"EDQUOT", &wire.Error{Code: 122}, syscall.EDQUOT},
		{"wrapped", errors.Join(errors.New("ctx"), &wire.Error{Code: 11}), syscall.EAGAIN},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := toErrno(tc.err); got != tc.want {
				t.Fatalf("toErrno = %d (%v), want %d (%v)", got, got, tc.want, tc.want)
			}
		})
	}
}
