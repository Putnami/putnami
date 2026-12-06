package http

import (
	"bytes"
	"compress/gzip"
	"strings"
	"sync"
)

// CompressionOptions configures the compression middleware.
type CompressionOptions struct {
	// Threshold is the minimum response body size in bytes to compress. Default: 1024.
	Threshold int
}

// compressibleTypes is the set of Content-Type prefixes that should be compressed.
var compressibleTypes = []string{
	"text/",
	"application/json",
	"application/xml",
	"application/javascript",
	"application/yaml",
	"image/svg+xml",
}

// gzipPool reuses gzip.Writer instances to reduce allocation pressure.
var gzipPool = sync.Pool{
	New: func() any {
		return gzip.NewWriter(nil)
	},
}

// Compression middleware applies gzip compression to responses when the client
// supports it and the response body exceeds the threshold.
//
//	server.Use(http.Compression(http.CompressionOptions{Threshold: 512}))
func Compression(opts CompressionOptions) Middleware {
	if opts.Threshold <= 0 {
		opts.Threshold = 1024
	}

	return func(ctx *Context, next Handler) *Response {
		resp := next(ctx)
		if resp == nil {
			return nil
		}

		// Skip if already encoded, or streamed: a stream is never buffered.
		if resp.headerValue("Content-Encoding") != "" || resp.stream != nil {
			return resp
		}

		// Check content type is compressible
		ct := resp.headerValue("Content-Type")
		if !isCompressible(ct) {
			return resp
		}

		// Compress only for a client whose Accept-Encoding accepts gzip. Another
		// client would get gzip, so a cache keeps one answer per coding.
		if NegotiateContentEncoding(strings.Join(ctx.Request.Header.Values("Accept-Encoding"), ","), "gzip") == "" {
			addVary(resp.Header(), "Accept-Encoding")
			return resp
		}

		// Serialize body to check size
		bodyBytes, err := resp.BodyBytes()
		if err != nil {
			return resp
		}
		if len(bodyBytes) < opts.Threshold {
			// Below the compression threshold: reuse the bytes we just
			// serialized so Response.WriteTo doesn't JSON-marshal the body a
			// second time. Only adopt them when the response carried a
			// structured body (raw was nil); otherwise leave it untouched.
			if resp.raw == nil {
				resp.raw = bodyBytes
				resp.body = nil
			}
			return resp
		}

		// Compress with gzip using pooled writer
		var buf bytes.Buffer
		gz, _ := gzipPool.Get().(*gzip.Writer) //nolint:errcheck // pool always returns *gzip.Writer
		if gz == nil {
			gz = gzip.NewWriter(&buf)
		} else {
			gz.Reset(&buf)
		}
		if _, err := gz.Write(bodyBytes); err != nil {
			gzipPool.Put(gz)
			return resp // Fall back to uncompressed
		}
		if err := gz.Close(); err != nil {
			gzipPool.Put(gz)
			return resp
		}
		gzipPool.Put(gz)

		compressed := &Response{Status: resp.Status, contentType: resp.contentType, hasContentType: resp.hasContentType, raw: buf.Bytes()}
		// Copy original headers
		header := compressed.Header()
		for key, values := range resp.header {
			for _, v := range values {
				header.Add(key, v)
			}
		}
		header.Set("Content-Encoding", "gzip")
		addVary(header, "Accept-Encoding")
		header.Del("Content-Length")
		return compressed
	}
}

func isCompressible(contentType string) bool {
	if contentType == "" {
		return false
	}
	ct := strings.ToLower(contentType)
	for _, prefix := range compressibleTypes {
		if strings.HasPrefix(ct, prefix) {
			return true
		}
	}
	return false
}
