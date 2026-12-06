package http

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// qualityValue matches a quality weight: 0 to 1, with at most three decimals.
var qualityValue = regexp.MustCompile(`^(?i:q)\s*=\s*(0(?:\.\d{0,3})?|1(?:\.0{0,3})?)$`)

// qualityParam matches a weight parameter, valid or not.
var qualityParam = regexp.MustCompile(`^(?i:q)\s*=`)

// NegotiateContentEncoding returns the content coding a response takes among the
// offered codings, listed in the server's order of preference, for a request's
// Accept-Encoding header (RFC 9110, section 12.5.3), or "" for no coding: the
// plain body.
//
// A header sent on several lines is one list: pass them joined with ",".
// A request without the header, or with an empty one, gets the plain body. A
// coding is acceptable when the header lists it, or "*", with a quality above 0:
// "gzip;q=0" refuses gzip. "x-gzip" names gzip, and names ignore case. The
// acceptable coding of highest quality wins; on a tie, the first offered. The
// plain body wins when the header lists "identity" with a higher quality.
//
// The TypeScript framework's negotiateContentEncoding applies the same rules.
func NegotiateContentEncoding(header string, offered ...string) string {
	codings := parseCodings(header)
	if len(codings) == 0 {
		return ""
	}
	anyQuality, hasAny := codings["*"]
	chosen := ""
	best := 0.0
	for _, coding := range offered {
		quality, listed := codings[coding]
		if !listed && hasAny {
			quality = anyQuality
		}
		if quality > best {
			chosen = coding
			best = quality
		}
	}
	if identity, listed := codings["identity"]; listed && identity > best {
		return ""
	}
	return chosen
}

// parseCodings returns the quality of each coding an Accept-Encoding header
// lists, by lower-case name. The first entry for a coding counts.
func parseCodings(header string) map[string]float64 {
	codings := map[string]float64{}
	for _, entry := range strings.Split(header, ",") {
		params := strings.Split(entry, ";")
		name := strings.ToLower(strings.TrimSpace(params[0]))
		if name == "" {
			continue
		}
		quality := 1.0
		for _, param := range params[1:] {
			param = strings.TrimSpace(param)
			if !qualityParam.MatchString(param) {
				continue
			}
			// A weight that is not a quality value accepts nothing: the plain body suits every client.
			quality = 0
			if match := qualityValue.FindStringSubmatch(param); match != nil {
				if parsed, err := strconv.ParseFloat(match[1], 64); err == nil {
					quality = parsed
				}
			}
		}
		if name == "x-gzip" {
			name = "gzip"
		}
		if _, seen := codings[name]; !seen {
			codings[name] = quality
		}
	}
	return codings
}

// addVary adds field to the Vary header and keeps the fields it already names,
// so one middleware never drops the field another one set. A "Vary: *" or a
// header that already names field stays as it is.
func addVary(header http.Header, field string) {
	for _, line := range header.Values("Vary") {
		for _, token := range strings.Split(line, ",") {
			token = strings.TrimSpace(token)
			if token == "*" || strings.EqualFold(token, field) {
				return
			}
		}
	}
	header.Add("Vary", field)
}
