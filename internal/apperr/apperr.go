package apperr

import "fmt"

// Error carries an HTTP status alongside a message, so handlers can return a
// single error and have the server map it to a response.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func New(code int, format string, args ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}
