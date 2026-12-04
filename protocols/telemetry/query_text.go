package telemetry

import "strings"

// SanitizeQueryText returns the db.query.text of a PostgreSQL statement: the
// statement with every literal replaced by ?, its comments removed, its
// whitespace collapsed to one space and trimmed, cut to MaxQueryTextLength
// code points. A literal is a string constant ('…', E'…', B'…', X'…', N'…',
// U&'…'), a dollar-quoted string ($$…$$, $tag$…$tag$) or a number. Positional
// placeholders ($1), keywords such as NULL and TRUE, and quoted identifiers
// stay as they are. An unterminated literal or comment runs to the end of the
// statement, and so does an unterminated quoted identifier, which becomes one
// ?. A cut never ends inside a quoted identifier. The result never holds a value the statement carried inline, and
// sanitizing it again returns it unchanged. The lexer reads strings as
// PostgreSQL does with standard_conforming_strings on, its default since 9.1:
// a backslash escapes only in an E'…' string.
func SanitizeQueryText(statement string) string {
	s := statement
	var out strings.Builder
	space := false
	emit := func(token string) {
		if space && out.Len() > 0 {
			out.WriteByte(' ')
		}
		space = false
		out.WriteString(token)
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			space = true
			i++
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			for i < len(s) && s[i] != '\n' {
				i++
			}
			space = true
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			i = skipBlockComment(s, i)
			space = true
		case c == '\'':
			i = skipQuoted(s, i, false)
			emit("?")
		case (c == 'E' || c == 'e') && i+1 < len(s) && s[i+1] == '\'':
			i = skipQuoted(s, i+1, true)
			emit("?")
		case (c == 'B' || c == 'b' || c == 'X' || c == 'x' || c == 'N' || c == 'n') && i+1 < len(s) && s[i+1] == '\'':
			i = skipQuoted(s, i+1, false)
			emit("?")
		case (c == 'U' || c == 'u') && i+2 < len(s) && s[i+1] == '&' && s[i+2] == '\'':
			i = skipQuoted(s, i+2, false)
			emit("?")
		case c == '"':
			end := skipQuotedIdentifier(s, i)
			if end > len(s) {
				// An unterminated identifier may swallow literals: hide it all.
				emit("?")
				i = len(s)
				break
			}
			emit(s[i:end])
			i = end
		case c == '$':
			if i+1 < len(s) && isDigit(s[i+1]) {
				end := i + 1
				for end < len(s) && isDigit(s[end]) {
					end++
				}
				emit(s[i:end])
				i = end
			} else if tag, ok := dollarTag(s, i); ok {
				closing := strings.Index(s[i+len(tag):], tag)
				if closing < 0 {
					i = len(s)
				} else {
					i += len(tag) + closing + len(tag)
				}
				emit("?")
			} else {
				emit("$")
				i++
			}
		case isDigit(c) || (c == '.' && i+1 < len(s) && isDigit(s[i+1])):
			i = skipNumber(s, i)
			emit("?")
		case isIdentStart(c):
			end := i + 1
			for end < len(s) && isIdentPart(s[end]) {
				end++
			}
			emit(s[i:end])
			i = end
		default:
			emit(s[i : i+1])
			i++
		}
	}
	return truncateQueryText(out.String())
}

// truncateQueryText cuts a sanitized text to MaxQueryTextLength code points.
// A cut inside a quoted identifier drops that identifier before the marker,
// so the cut text holds no unterminated identifier and sanitizes to itself.
func truncateQueryText(text string) string {
	cut := TruncateCodePoints(text, MaxQueryTextLength)
	if cut == text {
		return text
	}
	prefix := strings.TrimSuffix(cut, TruncationMarker)
	for i := 0; i < len(prefix); i++ {
		if prefix[i] != '"' {
			continue
		}
		end := skipQuotedIdentifier(prefix, i)
		if end > len(prefix) {
			return strings.TrimRight(prefix[:i], " ") + TruncationMarker
		}
		i = end - 1
	}
	return cut
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isIdentPart(c byte) bool { return isIdentStart(c) || isDigit(c) || c == '$' }

// skipBlockComment returns the index after the /* comment at i; PostgreSQL
// block comments nest.
func skipBlockComment(s string, i int) int {
	depth := 0
	for i < len(s) {
		switch {
		case s[i] == '/' && i+1 < len(s) && s[i+1] == '*':
			depth++
			i += 2
		case s[i] == '*' && i+1 < len(s) && s[i+1] == '/':
			depth--
			i += 2
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return i
}

// skipQuoted returns the index after the '…' string whose opening quote is at
// i: ” escapes a quote, and in an escape string so does a backslash.
func skipQuoted(s string, i int, backslash bool) int {
	i++
	for i < len(s) {
		switch {
		case backslash && s[i] == '\\':
			i += 2
		case s[i] == '\'':
			if i+1 >= len(s) || s[i+1] != '\'' {
				return i + 1
			}
			i += 2
		default:
			i++
		}
	}
	return len(s)
}

// skipQuotedIdentifier returns the index after the "…" identifier at i, or
// len(s)+1 when it is never closed.
func skipQuotedIdentifier(s string, i int) int {
	i++
	for i < len(s) {
		if s[i] == '"' {
			if i+1 < len(s) && s[i+1] == '"' {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(s) + 1
}

// dollarTag returns the $tag$ delimiter that opens at i: $$, or $, a tag and
// $. A tag starts like an identifier, a letter, _ or any non-ASCII
// character, and goes on with those and digits, as PostgreSQL reads it.
func dollarTag(s string, i int) (string, bool) {
	end := i + 1
	if end < len(s) && s[end] == '$' {
		return "$$", true
	}
	if end >= len(s) || !isIdentStart(s[end]) {
		return "", false
	}
	for end < len(s) && (isIdentStart(s[end]) || isDigit(s[end])) {
		end++
	}
	if end < len(s) && s[end] == '$' {
		return s[i : end+1], true
	}
	return "", false
}

// skipNumber returns the index after the numeric constant at i: decimal digits
// with underscores, a fraction and an exponent, or a 0x, 0o or 0b integer.
func skipNumber(s string, i int) int {
	if s[i] == '0' && i+1 < len(s) && strings.IndexByte("xXoObB", s[i+1]) >= 0 {
		i += 2
		for i < len(s) && (isDigit(s[i]) || s[i] == '_' || strings.IndexByte("abcdefABCDEF", s[i]) >= 0) {
			i++
		}
		return i
	}
	for i < len(s) && (isDigit(s[i]) || s[i] == '_') {
		i++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && (isDigit(s[i]) || s[i] == '_') {
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if j < len(s) && isDigit(s[j]) {
			for j < len(s) && isDigit(s[j]) {
				j++
			}
			i = j
		}
	}
	return i
}

// SummarizeQuery returns the db.operation.name and the db.collection.name of
// a sanitized statement. The operation is its first keyword in upper case,
// after any opening parentheses. The collection is the table that follows
// FROM in a SELECT or a DELETE, INTO in an INSERT, UPDATE, COPY, or TRUNCATE
// [TABLE], skipping ONLY, written as the statement names it, quotes removed;
// it is empty when that table is not a plain name, when a comma follows it or
// its alias or,
// after FROM, a parenthesis, as after a function, or
// when the statement, outside parentheses, also holds JOIN, USING, UNION,
// INTERSECT or EXCEPT, or FROM after an UPDATE: the operation then touches
// more than one collection.
func SummarizeQuery(sanitized string) (string, string) {
	tokens := tokenizeSQL(sanitized)
	start := 0
	for start < len(tokens) && tokens[start].text == "(" {
		start++
	}
	if start >= len(tokens) || tokens[start].kind != tokenWord {
		return "", ""
	}
	operation := strings.ToUpper(tokens[start].text)
	var after string
	switch operation {
	case "SELECT", "DELETE":
		after = "FROM"
	case "INSERT":
		after = "INTO"
	case "UPDATE", "COPY":
		after = operation
	case "TRUNCATE":
		after = operation
	default:
		return operation, ""
	}
	at := -1
	depth := 0
	for i := start; i < len(tokens); i++ {
		switch tokens[i].text {
		case "(":
			depth++
		case ")":
			depth--
		}
		if depth == 0 && tokens[i].kind == tokenWord && strings.EqualFold(tokens[i].text, after) {
			at = i + 1
			break
		}
	}
	if at < 0 {
		return operation, ""
	}
	if operation == "TRUNCATE" && at < len(tokens) && tokens[at].kind == tokenWord && strings.EqualFold(tokens[at].text, "TABLE") {
		at++
	}
	if at < len(tokens) && tokens[at].kind == tokenWord && strings.EqualFold(tokens[at].text, "ONLY") {
		at++
	}
	collection, next := readQualifiedName(tokens, at)
	if collection == "" {
		return operation, ""
	}
	next = skipAlias(tokens, next)
	if next < len(tokens) && (tokens[next].text == "," || (tokens[next].text == "(" && after == "FROM")) {
		return operation, ""
	}
	depth = 0
	for i := start; i < len(tokens); i++ {
		switch tokens[i].text {
		case "(":
			depth++
		case ")":
			depth--
		}
		if depth > 0 || tokens[i].kind != tokenWord {
			continue
		}
		word := strings.ToUpper(tokens[i].text)
		if word == "JOIN" || word == "USING" || word == "UNION" || word == "INTERSECT" || word == "EXCEPT" || (operation == "UPDATE" && word == "FROM") {
			return operation, ""
		}
	}
	return operation, collection
}

type tokenKind int

const (
	tokenWord tokenKind = iota
	tokenQuoted
	tokenOther
)

type sqlToken struct {
	kind tokenKind
	text string
}

func tokenizeSQL(s string) []sqlToken {
	var tokens []sqlToken
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ':
			i++
		case c == '"':
			end := min(skipQuotedIdentifier(s, i), len(s))
			inner := s[i+1 : end]
			inner = strings.TrimSuffix(inner, `"`)
			tokens = append(tokens, sqlToken{tokenQuoted, strings.ReplaceAll(inner, `""`, `"`)})
			i = end
		case isIdentStart(c):
			end := i + 1
			for end < len(s) && isIdentPart(s[end]) {
				end++
			}
			tokens = append(tokens, sqlToken{tokenWord, s[i:end]})
			i = end
		default:
			tokens = append(tokens, sqlToken{tokenOther, s[i : i+1]})
			i++
		}
	}
	return tokens
}

// readQualifiedName reads name(.name)* at i and returns it, its parts joined
// by dots, and the index after it.
func readQualifiedName(tokens []sqlToken, i int) (string, int) {
	var parts []string
	for {
		if i >= len(tokens) || tokens[i].kind == tokenOther {
			return "", i
		}
		parts = append(parts, tokens[i].text)
		i++
		if i < len(tokens) && tokens[i].text == "." {
			i++
			continue
		}
		return strings.Join(parts, "."), i
	}
}

// aliasStops are the keywords that may follow a table name and are no alias.
var aliasStops = map[string]bool{
	"CROSS": true, "DEFAULT": true, "EXCEPT": true, "FETCH": true, "FOR": true, "FROM": true,
	"FULL": true, "GROUP": true, "HAVING": true, "INNER": true, "INTERSECT": true, "JOIN": true,
	"LEFT": true, "LIMIT": true, "NATURAL": true, "OFFSET": true, "ON": true, "ORDER": true,
	"OVERRIDING": true, "RETURNING": true, "RIGHT": true, "SELECT": true, "SET": true,
	"TABLESAMPLE": true, "TO": true, "UNION": true, "USING": true, "VALUES": true, "WHERE": true,
	"WINDOW": true, "WITH": true,
}

// skipAlias returns the index after the alias, [AS] name, that follows a
// table at i, or i without one.
func skipAlias(tokens []sqlToken, i int) int {
	if i < len(tokens) && tokens[i].kind == tokenWord && strings.EqualFold(tokens[i].text, "AS") {
		return i + 2
	}
	if i < len(tokens) && (tokens[i].kind == tokenQuoted || (tokens[i].kind == tokenWord && !aliasStops[strings.ToUpper(tokens[i].text)])) {
		return i + 1
	}
	return i
}
