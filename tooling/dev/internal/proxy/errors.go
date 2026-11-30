package proxy

import "strings"

// Error codes. Stable: a caller branches on them, and the message around them
// is free to change.
const (
	// CodeNoFreePort reports a port range with no port left to allocate.
	CodeNoFreePort = "serve.no_free_port"
	// CodeProxyFailed reports a listener that could not be opened.
	CodeProxyFailed = "serve.proxy_failed"
	// CodeRecordFailed reports a record or a lock of the Putnami home that
	// could not be read, written or taken.
	CodeRecordFailed = "serve.record_failed"
)

// Error is a failure of this package: a stable code, the project it concerns
// (empty when it concerns the worktree), and a message.
type Error struct {
	Code    string
	Member  string
	Message string
	Err     error
}

func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString(e.Code)
	b.WriteString(": ")
	if e.Member != "" {
		b.WriteString(e.Member)
		b.WriteString(": ")
	}
	b.WriteString(e.Message)
	return b.String()
}

// Unwrap returns the underlying error, if any.
func (e *Error) Unwrap() error { return e.Err }

func newError(code, member, message string, err error) *Error {
	if err != nil {
		message += ": " + err.Error()
	}
	return &Error{Code: code, Member: member, Message: message, Err: err}
}
