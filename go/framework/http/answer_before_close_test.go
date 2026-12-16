package http

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.putnami.dev/protocol/features/spectest"
)

// A request that closes its connection gets the answer the server gives
// before it reads the body: net/http ends its side of the connection and
// waits before it closes, so the unread body sends no reset ahead of the
// answer.
func TestClosingRequestGetsTheAnswerGivenBeforeItsBodyIsRead(t *testing.T) {
	spectest.Proves(t, "go/http-services", "answer-before-close", "a-closing-request-gets-the-answer-given-before-its-body-is-read")
	url, _ := stalledBodyProbe{
		config: ServerConfig{ReadTimeout: time.Hour, WriteTimeout: time.Hour},
		handler: func(*Context) *Response {
			return NewResponse(http.StatusUnprocessableEntity)
		},
	}.serve(t)
	address := strings.TrimSuffix(strings.TrimPrefix(url, "http://"), "/upload")
	upload := bytes.Repeat([]byte("x"), 1<<20)
	for round := range 20 {
		conn, err := net.Dial("tcp", address)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		go func() {
			_, _ = fmt.Fprintf(conn, "POST /upload HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\nContent-Length: %d\r\n\r\n", len(upload))
			_, _ = conn.Write(upload)
		}()
		// The answer arrives in full; the reset the unread rest of the body
		// sends after the server's wait is not part of it.
		answer, _ := io.ReadAll(conn)
		_ = conn.Close()
		if !bytes.HasPrefix(answer, []byte("HTTP/1.1 422")) {
			t.Fatalf("round %d answered %q, want HTTP/1.1 422", round, answer)
		}
	}
}
