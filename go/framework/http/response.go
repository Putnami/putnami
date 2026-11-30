package http

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/textproto"
	"sync"

	perrors "go.putnami.dev/errors"
)

// Response represents an HTTP response with status, headers, and body.
type Response struct {
	Status     int
	StatusText string
	// header holds the headers once Header is first called, and is nil before.
	header http.Header
	// contentType holds the Content-Type a constructor set while
	// hasContentType is true; Header moves it into header.
	contentType    [1]string
	hasContentType bool
	body           any
	raw            []byte
	stream         *responseStream
}

// typedResponse returns a response with status and the Content-Type mediaType.
func typedResponse(status int, mediaType string) *Response {
	return &Response{Status: status, contentType: [1]string{mediaType}, hasContentType: true}
}

type responseStream struct {
	io.Reader
	once sync.Once
	err  error
}

func (s *responseStream) Close() error {
	s.once.Do(func() {
		if closer, ok := s.Reader.(io.Closer); ok {
			s.err = closer.Close()
		}
	})
	return s.err
}

// NewResponse creates a response with the given status code.
func NewResponse(status int) *Response {
	return &Response{Status: status}
}

// Header returns the response's header map, allocating it on the first call;
// the Content-Type a constructor set is in it. Until Header is called, the
// response holds no header map. Header changes the response: on a response
// that goroutines share, call it before sharing the response.
func (r *Response) Header() http.Header {
	if r.header == nil {
		r.header = make(http.Header, 1)
	}
	if r.hasContentType {
		r.header["Content-Type"] = r.contentType[:]
		r.hasContentType = false
	}
	return r.header
}

// headerValue returns the first value of key, a canonical header name, without
// allocating the header map.
func (r *Response) headerValue(key string) string {
	if r.hasContentType && key == "Content-Type" {
		return r.contentType[0]
	}
	return r.header.Get(key)
}

// JSON creates a JSON response with status 200.
func JSON(data any) *Response {
	r := typedResponse(http.StatusOK, "application/json")
	r.body = data
	return r
}

// JSONStatus creates a JSON response with a custom status code.
func JSONStatus(status int, data any) *Response {
	r := typedResponse(status, "application/json")
	r.body = data
	return r
}

// JSONBytes creates a JSON response from an already-encoded body. Use it to
// serve an immutable, pre-marshaled document so each request writes the same
// bytes (a copy in WriteTo) instead of re-encoding the value via reflection
// every time. The caller must not mutate data after passing it in.
func JSONBytes(data []byte) *Response {
	r := typedResponse(http.StatusOK, "application/json")
	r.raw = data
	return r
}

// Bytes creates a response that writes data verbatim under mediaType. Use it
// for a declared binary payload: the bytes reach the wire unchanged, with no
// JSON encoding, no base64 and no charset parameter appended to a media type
// that has no character set. The caller must not mutate data afterwards.
func Bytes(status int, mediaType string, data []byte) *Response {
	r := typedResponse(status, mediaType)
	r.raw = data
	return r
}

// Stream writes the source incrementally without converting it to a byte
// buffer. WriteTo owns and closes the source when it implements io.Closer.
// A response stream is consumed once and cannot be serialized with BodyBytes.
func Stream(status int, mediaType string, source io.Reader) *Response {
	if source == nil {
		source = http.NoBody
	}
	r := typedResponse(status, mediaType)
	r.stream = &responseStream{Reader: source}
	return r
}

// Text creates a plain text response.
func Text(text string) *Response {
	r := typedResponse(http.StatusOK, "text/plain; charset=utf-8")
	r.raw = []byte(text)
	return r
}

// Redirect creates a redirect response.
func Redirect(url string, status int) *Response {
	if status == 0 {
		status = http.StatusFound
	}
	r := NewResponse(status)
	r.Header().Set("Location", url)
	return r
}

// NoContent creates a 204 No Content response.
func NoContent() *Response {
	return NewResponse(http.StatusNoContent)
}

// NotFound creates a 404 response in the canonical error envelope, with the
// code not_found.
func NotFound() *Response {
	return errorEnvelope(http.StatusNotFound, perrors.CodeNotFound, "The requested resource was not found")
}

// Unauthorized creates a 401 response in the canonical error envelope, with
// the code unauthorized.
func Unauthorized() *Response {
	return errorEnvelope(http.StatusUnauthorized, perrors.CodeUnauthorized, "Authentication required")
}

// Forbidden creates a 403 response in the canonical error envelope, with the
// code forbidden.
func Forbidden() *Response {
	return errorEnvelope(http.StatusForbidden, perrors.CodeForbidden, "Insufficient permissions")
}

// InternalError creates a 500 response in the canonical error envelope, with
// the code internal. The client receives message verbatim.
func InternalError(message string) *Response {
	return errorEnvelope(http.StatusInternalServerError, perrors.CodeInternal, message)
}

// badRequest creates a 400 response in the canonical error envelope, with the
// code http.bad_request. The client receives message verbatim.
func badRequest(message string) *Response {
	return errorEnvelope(http.StatusBadRequest, perrors.CodeBadRequest, message)
}

// errorEnvelope creates a JSON response whose body is the canonical error
// envelope that ErrorResponse writes: {code, error, message}.
func errorEnvelope(status int, code perrors.Code, message string) *Response {
	return JSONStatus(status, perrors.HTTPErrorBody{
		Code:    string(code),
		Error:   http.StatusText(status),
		Message: message,
	})
}

// ErrorResponse converts a Putnami framework error to the canonical sanitized
// HTTP envelope. It is the provider-side counterpart of generated typed client
// errors and preserves stable error codes without exposing internal causes.
func ErrorResponse(err error) *Response {
	status, body := perrors.HTTPErrorResponse(err)
	return JSONStatus(status, body)
}

// WithStatus returns a copy with a different status code and its own headers.
func (r *Response) WithStatus(status int) *Response {
	copy := *r
	copy.Status = status
	copy.header = r.header.Clone()
	return &copy
}

// WithHeader returns a copy with an added header.
func (r *Response) WithHeader(key, value string) *Response {
	copy := *r
	copy.header = r.header.Clone()
	copy.Header().Set(key, value)
	return &copy
}

// BodyBytes serializes the response body to bytes.
// Returns the raw bytes if set, otherwise JSON-encodes the body.
func (r *Response) BodyBytes() ([]byte, error) {
	if r.stream != nil {
		return nil, fmt.Errorf("http: streamed response cannot be buffered with BodyBytes")
	}
	if r.raw != nil {
		return r.raw, nil
	}
	if r.body != nil {
		return json.Marshal(r.body)
	}
	return nil, nil
}

// writeHead copies the response headers to w and writes the status. A key w
// does not hold yet takes the response's values as they are, clipped so an
// append on w copies them first.
func (r *Response) writeHead(w http.ResponseWriter) {
	dst := w.Header()
	if r.hasContentType {
		addHeaderValues(dst, "Content-Type", r.contentType[:])
	}
	for key, values := range r.header {
		if len(values) == 0 {
			continue
		}
		addHeaderValues(dst, textproto.CanonicalMIMEHeaderKey(key), values)
	}
	status := r.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
}

// addHeaderValues adds values under key, a canonical header name, to dst: after
// the values dst holds, or as they are, clipped so an append on dst copies them
// first.
func addHeaderValues(dst http.Header, key string, values []string) {
	if existing := dst[key]; len(existing) > 0 {
		dst[key] = append(existing, values...)
		return
	}
	dst[key] = values[:len(values):len(values)]
}

// WriteTo writes the response to an http.ResponseWriter.
func (r *Response) WriteTo(w http.ResponseWriter) (retErr error) {
	r.writeHead(w)

	// Write body
	if r.stream != nil {
		defer func() {
			if err := r.stream.Close(); retErr == nil {
				retErr = err
			}
		}()
		_, retErr = io.Copy(w, r.stream)
		return retErr
	}
	return r.writeBody(w)
}

// writeBody writes a body held in memory to w.
func (r *Response) writeBody(w io.Writer) error {
	if r.raw != nil {
		_, err := w.Write(r.raw)
		return err
	}
	if r.body != nil {
		return json.NewEncoder(w).Encode(r.body)
	}
	return nil
}
