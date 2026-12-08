package tuner

import (
	"fmt"
	"strings"
	"time"
)

// AlertRule is the subset of a Prometheus alerting rule alert-tuner needs.
type AlertRule struct {
	Name string
	Expr string
	For  time.Duration
}

// FindAlert extracts one alerting rule from a Prometheus rules file.
//
// alert-tuner ships as a single dependency-free binary (it is meant to run in
// air-gapped environments too), so this is a small purpose-built reader for
// the rule-file layout rather than a full YAML parser. It understands inline
// and quoted values and block scalars (|, |-, >, >-) for expr. For anything
// more exotic, pass --expr and --for directly.
func FindAlert(text, name string) (AlertRule, error) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	for i, line := range lines {
		key, val, keyCol, dashCol, ok := splitKey(line)
		if !ok || key != "alert" || unquote(val) != name {
			continue
		}

		// Locate the start of this list item ("- ...") at or above line i.
		start := i
		if dashCol < 0 {
			for j := i - 1; j >= 0; j-- {
				_, _, kc, dc, ok := splitKey(lines[j])
				if !ok {
					continue
				}
				if dc >= 0 && kc == keyCol {
					start, dashCol = j, dc
					break
				}
				if kc < keyCol {
					break
				}
			}
		}
		// The item ends at the next line indented at or left of the dash.
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			ind := indentOf(lines[j])
			if (dashCol >= 0 && ind <= dashCol) || (dashCol < 0 && ind < keyCol) {
				end = j
				break
			}
		}

		rule := AlertRule{Name: name}
		haveExpr := false
		for j := start; j < end; j++ {
			k, v, kc, _, ok := splitKey(lines[j])
			if !ok || kc != keyCol {
				continue
			}
			switch k {
			case "expr":
				rule.Expr = readScalar(v, lines, j, kc, end)
				haveExpr = true
			case "for":
				d, err := ParseDuration(unquote(v))
				if err != nil {
					return AlertRule{}, fmt.Errorf("alert %q: %w", name, err)
				}
				rule.For = d
			}
		}
		if !haveExpr || strings.TrimSpace(rule.Expr) == "" {
			return AlertRule{}, fmt.Errorf("alert %q found but its expr could not be read; pass it with --expr", name)
		}
		return rule, nil
	}
	return AlertRule{}, fmt.Errorf("alert %q not found in rules file", name)
}

// splitKey parses "  - key: value" / "  key: value".
func splitKey(line string) (key, val string, keyCol, dashCol int, ok bool) {
	dashCol = -1
	ind := indentOf(line)
	rest := line[ind:]
	col := ind
	if strings.HasPrefix(rest, "- ") {
		dashCol = ind
		trimmed := strings.TrimLeft(rest[1:], " ")
		col += len(rest) - len(trimmed)
		rest = trimmed
	}
	idx := strings.Index(rest, ":")
	if idx <= 0 {
		return "", "", 0, 0, false
	}
	key = rest[:idx]
	if strings.ContainsAny(key, " \t\"'{[") {
		return "", "", 0, 0, false
	}
	after := rest[idx+1:]
	if after != "" && after[0] != ' ' && after[0] != '\t' {
		return "", "", 0, 0, false
	}
	return key, strings.TrimSpace(after), col, dashCol, true
}

func readScalar(v string, lines []string, at, keyCol, end int) string {
	v = stripComment(v)
	block := v == "|" || v == "|-" || v == "|+" || v == ">" || v == ">-" || v == ">+"
	if v != "" && !block {
		val := unquote(v)
		// plain multi-line scalar continuation
		for j := at + 1; j < end; j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" {
				continue
			}
			if indentOf(lines[j]) <= keyCol {
				break
			}
			val += " " + t
		}
		return val
	}
	var parts []string
	for j := at + 1; j < end; j++ {
		t := strings.TrimSpace(lines[j])
		if t == "" {
			parts = append(parts, "")
			continue
		}
		if indentOf(lines[j]) <= keyCol {
			break
		}
		parts = append(parts, t)
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func stripComment(v string) string {
	if strings.HasPrefix(v, "#") {
		return ""
	}
	if i := strings.Index(v, " #"); i >= 0 && !strings.HasPrefix(v, "\"") && !strings.HasPrefix(v, "'") {
		return strings.TrimSpace(v[:i])
	}
	return v
}

func unquote(v string) string {
	v = strings.TrimSpace(v)
	// drop anything (e.g. a comment) after a closing quote
	if len(v) > 1 && (v[0] == '\'' || v[0] == '"') {
		q := v[0]
		for i := 1; i < len(v); i++ {
			if q == '"' && v[i] == '\\' {
				i++
				continue
			}
			if v[i] == q {
				if q == '\'' && i+1 < len(v) && v[i+1] == '\'' {
					i++
					continue
				}
				v = v[:i+1]
				break
			}
		}
	}
	if len(v) >= 2 {
		if v[0] == '\'' && v[len(v)-1] == '\'' {
			return strings.ReplaceAll(v[1:len(v)-1], "''", "'")
		}
		if v[0] == '"' && v[len(v)-1] == '"' {
			s := v[1 : len(v)-1]
			s = strings.ReplaceAll(s, `\"`, `"`)
			return strings.ReplaceAll(s, `\\`, `\`)
		}
	}
	return stripComment(v)
}

func indentOf(s string) int {
	n := 0
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	return n
}
