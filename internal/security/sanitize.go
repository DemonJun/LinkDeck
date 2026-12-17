package security

import (
	"fmt"
	"strings"
	"unicode"
)

// SanitizeNodeName strips control characters, newlines, and delimiters that could cause
// config injection in Surge/Loon INI formats or break client parsers.
func SanitizeNodeName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		if r == '\r' || r == '\n' || r == '\t' || unicode.IsControl(r) {
			b.WriteByte(' ')
			continue
		}
		switch r {
		case '=', ',', '"', ';', '#':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Join(strings.Fields(b.String()), " ")
	if cleaned == "" {
		return "Unnamed Node"
	}
	if len(cleaned) > 80 {
		cleaned = cleaned[:80]
	}
	return cleaned
}

// ValidateFieldNoControl rejects strings containing CR/LF or NUL bytes to prevent config injection.
func ValidateFieldNoControl(field, val string) error {
	for _, r := range val {
		if r == '\r' || r == '\n' || r == 0 {
			return fmt.Errorf("field %s contains forbidden control character", field)
		}
	}
	return nil
}

// ValidateHost checks that a server hostname or IP contains no whitespace, commas, quotes, or control chars.
func ValidateHost(host string) error {
	h := strings.TrimSpace(host)
	if h == "" || len(h) > 253 {
		return fmt.Errorf("invalid server host length")
	}
	for _, r := range h {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == ',' || r == '=' || r == '"' || r == '\'' || r == ';' {
			return fmt.Errorf("invalid character in server host")
		}
	}
	return nil
}

// ValidatePort checks TCP/UDP port bounds.
func ValidatePort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	return nil
}
