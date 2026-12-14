package objectstore

import (
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
)

// Error is an error with the Connect code a feature's RPC should return for
// it. Features return the package's errors as they are.
type Error struct {
	code connect.Code
	msg  string
	err  error
}

func newError(code connect.Code, format string, args ...any) *Error {
	return &Error{code: code, msg: fmt.Sprintf(format, args...)}
}

func wrapError(code connect.Code, err error, format string, args ...any) *Error {
	return &Error{code: code, msg: fmt.Sprintf(format, args...), err: err}
}

func (e *Error) Error() string {
	if e.err != nil {
		return e.msg + ": " + e.err.Error()
	}
	return e.msg
}

// Code is the Connect code for the error.
func (e *Error) Code() connect.Code { return e.code }

func (e *Error) Unwrap() error { return e.err }

// UnsupportedChecksumError is returned when no checksum in an upload request
// uses an algorithm the purpose accepts. Its code is InvalidArgument, and
// the public API carries Accepted in an UnsupportedChecksum detail.
type UnsupportedChecksumError struct {
	// Accepted lists the purpose's algorithms in order of preference.
	Accepted []Algorithm
}

func (e *UnsupportedChecksumError) Error() string {
	names := make([]string, len(e.Accepted))
	for i, a := range e.Accepted {
		names[i] = string(a)
	}
	return "no checksum uses an accepted algorithm; accepted: " + strings.Join(names, ", ")
}

// Code is always InvalidArgument.
func (e *UnsupportedChecksumError) Code() connect.Code { return connect.CodeInvalidArgument }

type codedError interface {
	error
	Code() connect.Code
}

// CodeOf returns the Connect code for an error from this package, or
// Unknown for any other error.
func CodeOf(err error) connect.Code {
	if coded, ok := errors.AsType[codedError](err); ok {
		return coded.Code()
	}
	return connect.CodeUnknown
}
