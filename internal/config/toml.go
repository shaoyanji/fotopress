package config

import (
	"fmt"
	"strconv"
	"strings"
)

// parseTOML parses the small TOML subset fotopress needs: [table.sub]
// headers, bare or quoted keys, and string, integer, float, boolean and flat
// string-array values. It returns nested map[string]any.
func parseTOML(src string) (map[string]any, error) {
	root := map[string]any{}
	cur := root
	for n, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(stripComment(raw))
		if line == "" {
			continue
		}
		fail := func(msg string) error { return fmt.Errorf("config: line %d: %s", n+1, msg) }
		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") || strings.HasPrefix(line, "[[") {
				return nil, fail("unsupported table header")
			}
			path, err := splitKey(line[1 : len(line)-1])
			if err != nil {
				return nil, fail(err.Error())
			}
			cur = root
			for _, p := range path {
				next, ok := cur[p]
				if !ok {
					m := map[string]any{}
					cur[p] = m
					cur = m
					continue
				}
				m, ok := next.(map[string]any)
				if !ok {
					return nil, fail("table " + p + " conflicts with a value")
				}
				cur = m
			}
			continue
		}
		eq := indexOutsideQuotes(line, '=')
		if eq < 0 {
			return nil, fail("expected key = value")
		}
		keyPath, err := splitKey(line[:eq])
		if err != nil || len(keyPath) != 1 {
			return nil, fail("invalid key")
		}
		val, err := parseValue(strings.TrimSpace(line[eq+1:]))
		if err != nil {
			return nil, fail(err.Error())
		}
		if _, dup := cur[keyPath[0]]; dup {
			return nil, fail("duplicate key " + keyPath[0])
		}
		cur[keyPath[0]] = val
	}
	return root, nil
}

func stripComment(s string) string {
	if i := indexOutsideQuotes(s, '#'); i >= 0 {
		return s[:i]
	}
	return s
}

func indexOutsideQuotes(s string, c byte) int {
	var q byte
	for i := 0; i < len(s); i++ {
		switch {
		case q == '"' && s[i] == '\\':
			i++ // skip the escaped character
		case q != 0:
			if s[i] == q {
				q = 0
			}
		case s[i] == '"' || s[i] == '\'':
			q = s[i]
		case s[i] == c:
			return i
		}
	}
	return -1
}

// splitKey splits a dotted key, honouring quotes ("a.b".c).
func splitKey(s string) ([]string, error) {
	var parts []string
	s = strings.TrimSpace(s)
	for s != "" {
		var part string
		switch s[0] {
		case '"', '\'':
			end := strings.IndexByte(s[1:], s[0])
			if end < 0 {
				return nil, fmt.Errorf("unterminated quoted key")
			}
			part, s = s[1:1+end], strings.TrimSpace(s[end+2:])
		default:
			end := strings.IndexByte(s, '.')
			if end < 0 {
				end = len(s)
			}
			part, s = strings.TrimSpace(s[:end]), s[end:]
			if part == "" || strings.ContainsAny(part, " \t=\"'[]") {
				return nil, fmt.Errorf("invalid bare key %q", part)
			}
		}
		parts = append(parts, part)
		if s == "" {
			break
		}
		if s[0] != '.' {
			return nil, fmt.Errorf("expected '.' in key")
		}
		s = strings.TrimSpace(s[1:])
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty key")
	}
	return parts, nil
}

func parseValue(s string) (any, error) {
	switch {
	case s == "":
		return nil, fmt.Errorf("missing value")
	case s[0] == '"':
		v, err := strconv.Unquote(s)
		if err != nil {
			return nil, fmt.Errorf("invalid string %s", s)
		}
		return v, nil
	case s[0] == '\'':
		if len(s) < 2 || s[len(s)-1] != '\'' {
			return nil, fmt.Errorf("unterminated string")
		}
		return s[1 : len(s)-1], nil
	case s == "true":
		return true, nil
	case s == "false":
		return false, nil
	case s[0] == '[':
		if s[len(s)-1] != ']' {
			return nil, fmt.Errorf("unterminated array")
		}
		inner := strings.TrimSpace(s[1 : len(s)-1])
		out := []any{}
		for inner != "" {
			var item string
			if i := indexOutsideQuotes(inner, ','); i >= 0 {
				item, inner = inner[:i], strings.TrimSpace(inner[i+1:])
			} else {
				item, inner = inner, ""
			}
			v, err := parseValue(strings.TrimSpace(item))
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	}
	clean := strings.ReplaceAll(s, "_", "")
	if i, err := strconv.ParseInt(clean, 10, 64); err == nil {
		return i, nil
	}
	if f, err := strconv.ParseFloat(clean, 64); err == nil {
		return f, nil
	}
	return nil, fmt.Errorf("unsupported value %q", s)
}
