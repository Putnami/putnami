package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	cache "go.putnami.dev/protocol/cache"
)

// EntryResult mirrors the job result stored as result.json inside a blob.
type EntryResult struct {
	Status string              `json:"status"`
	Data   map[string]any      `json:"data,omitempty"`
	Error  *EntryError         `json:"error,omitempty"`
	Events []cache.ActionEvent `json:"events,omitempty"`
}

// EntryError is the error component of a result.
type EntryError struct {
	Message string `json:"message,omitempty"`
	Code    string `json:"code,omitempty"`
}

// EntryMetadata is stored as meta.json inside each blob directory.
type EntryMetadata struct {
	// Hash is the content-addressed key for this entry.
	Hash string `json:"hash"`

	// CreatedAt is when the entry was first stored.
	CreatedAt time.Time `json:"createdAt"`

	// Extension is the extension that produced this entry.
	Extension string `json:"extension"`

	// Task is the task name (e.g., "build~transpile").
	Task string `json:"task"`

	// Project is the project name.
	Project string `json:"project"`

	// Duration is how long the job took (in milliseconds).
	DurationMs int64 `json:"durationMs"`

	// Size is the total size of the blob directory (files + metadata) in bytes.
	Size int64 `json:"size"`

	// OutputFiles lists the relative paths of files in the files/ directory.
	OutputFiles []string `json:"outputFiles,omitempty"`
}

// SourceMutationDataKey is the cache-private key of a result's data that
// records a successful source-writing task changed one of its keyed inputs
// (jobs/cachekey owns its meaning). The store reads it into the result head,
// so a lookup tells such an entry apart without decoding the result's data.
const SourceMutationDataKey = "__putnami_source_mutation_v1"

// EntryResultHead is what a lookup decodes of result.json: the status, the
// error and the source-mutation bit, into their own types. The extension's
// open data and the recorded events stay as bytes until a hit is served
// (TaskEntry.DecodeResult), so a lookup that only asks whether an entry is
// there, or whether it may be served, builds no generic JSON tree.
type EntryResultHead struct {
	Status        string
	Error         *EntryError
	SourceMutated bool
}

// decodeResultHead decodes the head of result.json, and fails exactly where
// UnmarshalResult would: on bytes that are not one JSON value, and on a
// status, error, data or event of another type. It also fails on a
// source-mutation bit that is not a boolean, which UnmarshalResult reads as
// false: such an entry is a miss, never a hit. So an entry whose head decodes
// always decodes whole when it is served. The events and the data are
// checked by their shape only (eventShape), which builds nothing.
func decodeResultHead(data []byte) (EntryResultHead, error) {
	var head struct {
		Status string       `json:"status"`
		Error  *EntryError  `json:"error,omitempty"`
		Data   dataHead     `json:"data,omitempty"`
		Events []eventShape `json:"events,omitempty"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return EntryResultHead{}, err
	}
	out := EntryResultHead{Status: head.Status, Error: head.Error}
	if head.Data.present {
		if !head.Data.boolean {
			return EntryResultHead{}, errShape
		}
		out.SourceMutated = head.Data.mutated
	}
	return out, nil
}

// eventShape accepts what cache.ActionEvent decodes from, field by field,
// without keeping a value. Its fields have no size, so a slice of them
// allocates nothing.
type eventShape struct {
	Version shape[int]        `json:"v,omitempty"`
	Type    shape[string]     `json:"type"`
	Time    shape[string]     `json:"time,omitempty"`
	Level   shape[string]     `json:"level,omitempty"`
	Message shape[string]     `json:"message,omitempty"`
	Data    shape[objectKind] `json:"data,omitempty"`
}

// objectKind names a JSON object as a shape's kind: what a field of a map
// type decodes from.
type objectKind struct{}

// dataHead is what the head keeps of the result's data: whether the
// source-mutation bit is there at its exact key, as the served result's map
// reads it, and whether it is a boolean. A field tag would also match a key
// that differs only by case or by Unicode folding. It accepts what the data
// object decodes from, and builds nothing.
type dataHead struct {
	present, mutated, boolean bool
}

// UnmarshalJSON scans the top-level members of b, which json.Unmarshal has
// already checked is valid JSON. The last member at the exact key wins, as
// in a decoded map.
func (d *dataHead) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		// A null data drops the map a decode built so far.
		*d = dataHead{}
		return nil
	}
	if len(b) == 0 || b[0] != '{' || !numbersFitFloat64(b) {
		return errShape
	}
	skipSpace := func(i int) int {
		for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r' || b[i] == ',' || b[i] == ':') {
			i++
		}
		return i
	}
	endOfString := func(i int) int { // i is at the opening quote; returns past the closing one
		for i++; i < len(b) && b[i] != '"'; i++ {
			if b[i] == '\\' {
				i++
			}
		}
		return i + 1
	}
	endOfValue := func(i int) int { // i is at the value; returns past it
		switch {
		case i >= len(b):
			return i
		case b[i] == '"':
			return endOfString(i)
		case b[i] == '{' || b[i] == '[':
			for depth := 0; i < len(b); {
				switch b[i] {
				case '"':
					i = endOfString(i)
					continue
				case '{', '[':
					depth++
				case '}', ']':
					depth--
					if depth == 0 {
						return i + 1
					}
				}
				i++
			}
			return i
		}
		for i < len(b) && strings.IndexByte(",}] \t\n\r", b[i]) < 0 {
			i++
		}
		return i
	}
	for i := skipSpace(1); i < len(b) && b[i] == '"'; {
		keyEnd := endOfString(i)
		key := b[i:keyEnd]
		exact := string(key) == `"`+SourceMutationDataKey+`"`
		if !exact && bytes.IndexByte(key, '\\') >= 0 {
			var unescaped string
			if err := json.Unmarshal(key, &unescaped); err != nil {
				return err
			}
			exact = unescaped == SourceMutationDataKey
		}
		start := skipSpace(keyEnd)
		end := endOfValue(start)
		if exact {
			value := bytes.TrimSpace(b[start:end])
			d.present = true
			d.mutated = string(value) == "true"
			d.boolean = d.mutated || string(value) == "false"
		}
		i = skipSpace(end)
	}
	return nil
}

// numbersFitFloat64 reports whether every number of the JSON value b decodes
// into a float64, as a value of type any decodes it: a number past float64's
// range fails that decode. Only a number with an exponent or of more than
// 300 characters can be past it, so only those are parsed.
func numbersFitFloat64(b []byte) bool {
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '"':
			for i++; i < len(b) && b[i] != '"'; i++ {
				if b[i] == '\\' {
					i++
				}
			}
		case c == '-' || (c >= '0' && c <= '9'):
			start, exponent := i, false
			for ; i < len(b); i++ {
				c := b[i]
				if c == 'e' || c == 'E' {
					exponent = true
				} else if !(c == '-' || c == '+' || c == '.' || (c >= '0' && c <= '9')) {
					break
				}
			}
			if exponent || i-start > 300 {
				if _, err := strconv.ParseFloat(string(b[start:i]), 64); err != nil {
					return false
				}
			}
			i--
		}
	}
	return true
}

// errShape is the error a value of another shape fails with.
var errShape = errors.New("result.json value has the wrong type")

// shape accepts null, and the JSON values a field of kind K decodes from: a
// string for string, an object for objectKind, and for int an optional minus
// sign and digits within int's range.
type shape[K any] struct{}

func (*shape[K]) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	var kind K
	switch any(kind).(type) {
	case string:
		if len(b) > 0 && b[0] == '"' {
			return nil
		}
	case objectKind:
		if len(b) > 0 && b[0] == '{' && numbersFitFloat64(b) {
			return nil
		}
	case int:
		digits := b
		if len(digits) > 0 && digits[0] == '-' {
			digits = digits[1:]
		}
		if len(digits) == 0 {
			return errShape
		}
		for _, c := range digits {
			if c < '0' || c > '9' {
				return errShape
			}
		}
		// 18 digits always fit an int64; a longer literal, or a 32-bit int, is
		// checked the way an int field checks it.
		if len(digits) <= 18 && strconv.IntSize == 64 {
			return nil
		}
		if _, err := strconv.ParseInt(string(b), 10, strconv.IntSize); err == nil {
			return nil
		}
	}
	return errShape
}

// UnmarshalResult deserializes a result from JSON.
func UnmarshalResult(data []byte) (*EntryResult, error) {
	var r EntryResult
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// UnmarshalMetadata deserializes metadata from JSON.
func UnmarshalMetadata(data []byte) (*EntryMetadata, error) {
	var m EntryMetadata
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &m, nil
}
