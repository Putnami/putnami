package importcheck

import (
	"bytes"
	"regexp"
)

// Import is one module specifier a source file reads.
type Import struct {
	// Specifier is the module specifier as written.
	Specifier string
	// Line is the 1-based line of the specifier's keyword.
	Line int
	// StartLine is the 1-based line the statement starts on: the line of its
	// import or export keyword, for a specifier after "from".
	StartLine int
}

// importForm matches every form that reads a module: `from "x"` (an import or
// an export, a type import included), `import "x"`, `import("x")`,
// `require("x")`, `require.resolve("x")` and `import.meta.resolve("x")`.
var importForm = regexp.MustCompile(`\b(?:from|import(?:\.meta\.resolve)?|require(?:\.resolve)?)\s*\(?\s*["']([^"'\r\n]+)["']`)

// Imports returns the module specifiers a TypeScript or JavaScript source
// reads, in order. Text in a comment, a template literal, a regular
// expression or a string literal is not code, so an import written there is
// not read; a keyword after a "." is a member (Array.from), not an import.
func Imports(source []byte) []Import {
	code := codeMask(source)
	var imports []Import
	// Lines are counted forward from the last match, so a file with many
	// imports is read once.
	counted, line := 0, 1
	lineOf := func(offset int) int {
		if offset < counted {
			return line - bytes.Count(source[offset:counted], []byte("\n"))
		}
		line += bytes.Count(source[counted:offset], []byte("\n"))
		counted = offset
		return line
	}
	for _, match := range importForm.FindAllSubmatchIndex(source, -1) {
		start := match[0]
		if !code[start] || previousSignificant(source, code, start) == '.' {
			continue
		}
		isFrom := bytes.HasPrefix(source[start:], []byte("from"))
		// `from("x")` is a call (rxjs), never the from of a statement.
		if isFrom && bytes.IndexByte(source[start:match[2]], '(') >= 0 {
			continue
		}
		startLine := 0
		if isFrom {
			if keyword := statementKeyword(source, code, start); keyword >= 0 {
				startLine = lineOf(keyword)
			}
		}
		line := lineOf(start)
		if startLine == 0 {
			startLine = line
		}
		imports = append(imports, Import{
			Specifier: string(source[match[2]:match[3]]),
			Line:      line,
			StartLine: startLine,
		})
	}
	return imports
}

// statementKeyword returns the offset of the import or export keyword, in
// code, that the "from" at offset at closes, or -1.
func statementKeyword(source []byte, code []bool, at int) int {
	for i := at - 1; i >= 0; i-- {
		if !code[i] || !isIdentByte(source[i]) || (i > 0 && isIdentByte(source[i-1])) {
			continue
		}
		rest := source[i:at]
		for _, keyword := range []string{"import", "export"} {
			if bytes.HasPrefix(rest, []byte(keyword)) && (len(rest) == len(keyword) || !isIdentByte(rest[len(keyword)])) {
				return i
			}
		}
	}
	return -1
}

// previousSignificant returns the last code byte before at that is not
// whitespace, or 0.
func previousSignificant(source []byte, code []bool, at int) byte {
	for i := at - 1; i >= 0; i-- {
		if !code[i] {
			return 0
		}
		switch source[i] {
		case ' ', '\t', '\r', '\n':
			continue
		}
		return source[i]
	}
	return 0
}

// codeMask marks each byte of source that is code: outside comments, string
// literals, template literal text and regular expression literals. The
// quotes of a string literal are code, so a specifier's opening quote follows
// code.
func codeMask(source []byte) []bool {
	code := make([]bool, len(source))
	// templates holds, for each open template expression `${`, the brace
	// depth it opened at.
	var templates []int
	depth := 0
	last := byte(0) // last significant code byte, for the regex heuristic
	lastWord := ""  // last identifier, for the regex heuristic
	n := len(source)
	i := 0
	for i < n {
		c := source[i]
		switch {
		case c == '/' && i+1 < n && source[i+1] == '/':
			for i < n && source[i] != '\n' {
				i++
			}
			continue
		case c == '/' && i+1 < n && source[i+1] == '*':
			end := bytes.Index(source[i+2:], []byte("*/"))
			if end < 0 {
				return code
			}
			i += end + 4
			continue
		case c == '\'' || c == '"':
			code[i] = true
			i = skipString(source, i, c)
			if i-1 < n && i-1 >= 0 {
				code[i-1] = true
			}
			last, lastWord = c, ""
			continue
		case c == '`':
			i = skipTemplate(source, i+1)
			if i < 0 {
				return code
			}
			if i < n && source[i] == '$' {
				// A `${` opens an expression: code until its closing brace.
				templates = append(templates, depth)
				depth++
				i += 2
				last, lastWord = '{', ""
				continue
			}
			i++ // the closing backtick
			last, lastWord = '`', ""
			continue
		case c == '/' && regexAllowed(last, lastWord) && !postfixUpdate(source, code, i):
			i = skipRegex(source, i+1)
			last, lastWord = '/', ""
			continue
		case c == '{':
			depth++
		case c == '}':
			depth--
			if len(templates) > 0 && templates[len(templates)-1] == depth {
				templates = templates[:len(templates)-1]
				i = skipTemplate(source, i+1)
				if i < 0 {
					return code
				}
				if i < n && source[i] == '$' {
					templates = append(templates, depth)
					depth++
					i += 2
					last, lastWord = '{', ""
					continue
				}
				i++
				last, lastWord = '`', ""
				continue
			}
		}
		code[i] = true
		if isIdentByte(c) {
			start := i
			for i < n && isIdentByte(source[i]) {
				code[i] = true
				i++
			}
			last, lastWord = source[i-1], string(source[start:i])
			continue
		}
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			last, lastWord = c, ""
		}
		i++
	}
	return code
}

// skipString returns the index after the string literal opened at i.
func skipString(source []byte, i int, quote byte) int {
	for j := i + 1; j < len(source); j++ {
		switch source[j] {
		case '\\':
			j++
		case quote, '\n':
			return j + 1
		}
	}
	return len(source)
}

// skipTemplate returns the index of the closing backtick or of the "$" of a
// "${" in the template text starting at i, or -1 when the source ends first.
func skipTemplate(source []byte, i int) int {
	for j := i; j < len(source); j++ {
		switch source[j] {
		case '\\':
			j++
		case '`':
			return j
		case '$':
			if j+1 < len(source) && source[j+1] == '{' {
				return j
			}
		}
	}
	return -1
}

// skipRegex returns the index after the regular expression literal whose body
// starts at i, its flags included.
func skipRegex(source []byte, i int) int {
	inClass := false
	for j := i; j < len(source); j++ {
		switch source[j] {
		case '\\':
			j++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '\n':
			return j
		case '/':
			if inClass {
				continue
			}
			j++
			for j < len(source) && isIdentByte(source[j]) {
				j++
			}
			return j
		}
	}
	return len(source)
}

// postfixUpdate reports whether the code before the "/" at i ends with a
// postfix ++ or --, after which a "/" divides.
func postfixUpdate(source []byte, code []bool, i int) bool {
	j := i - 1
	for j >= 0 && (source[j] == ' ' || source[j] == '\t') {
		j--
	}
	return j >= 1 && code[j] && code[j-1] && (source[j] == '+' || source[j] == '-') && source[j-1] == source[j]
}

// regexKeywords are the words after which a "/" starts a regular expression.
var regexKeywords = map[string]bool{
	"return": true, "typeof": true, "instanceof": true, "in": true, "of": true,
	"new": true, "delete": true, "void": true, "throw": true, "case": true,
	"do": true, "else": true, "yield": true, "await": true,
}

// regexAllowed reports whether a "/" after the given code starts a regular
// expression rather than a division.
func regexAllowed(last byte, lastWord string) bool {
	if lastWord != "" {
		return regexKeywords[lastWord]
	}
	switch last {
	case 0, '(', ',', '=', ':', '[', '!', '&', '|', '?', '{', '}', ';', '+', '-', '*', '%', '<', '>', '~', '^':
		return true
	}
	return false
}

// isIdentByte reports whether c can be part of an identifier.
func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
