package tuner

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Comparison is an alerting expression split into the part that produces
// values (Query) and the threshold filter applied to it.
type Comparison struct {
	Query     string
	Op        string
	Threshold float64
}

// Holds reports whether value v passes the comparison against threshold thr.
func (c Comparison) Holds(v, thr float64) bool {
	if math.IsNaN(v) {
		return false
	}
	switch c.Op {
	case ">":
		return v > thr
	case ">=":
		return v >= thr
	case "<":
		return v < thr
	case "<=":
		return v <= thr
	case "==":
		return v == thr
	case "!=":
		return v != thr
	}
	return false
}

// Direction is +1 when raising the threshold makes the alert quieter
// (> and >=), -1 when lowering it does (< and <=), and 0 otherwise.
func (c Comparison) Direction() int {
	switch c.Op {
	case ">", ">=":
		return 1
	case "<", "<=":
		return -1
	}
	return 0
}

var flipOp = map[string]string{">": "<", "<": ">", ">=": "<=", "<=": ">=", "==": "==", "!=": "!="}

// ParseComparison splits a PromQL alerting expression of the form
// `<query> <op> <number>` (or `<number> <op> <query>`).
// It deliberately supports only a single top-level comparison against a
// scalar literal: that is the shape whose threshold can be swept.
func ParseComparison(expr string) (Comparison, error) {
	s := strings.TrimSpace(expr)
	if s == "" {
		return Comparison{}, fmt.Errorf("empty expression")
	}

	type hit struct {
		pos int
		op  string
	}
	var hits []hit
	depth := 0
	var quote rune
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if quote != 0 {
			if r == '\\' && quote != '`' {
				i++
				continue
			}
			if r == quote {
				quote = 0
			}
			continue
		}
		switch r {
		case '"', '\'', '`':
			quote = r
			continue
		case '(', '[', '{':
			depth++
			continue
		case ')', ']', '}':
			depth--
			continue
		case '#':
			// comment until end of line
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
			continue
		}
		if depth != 0 {
			continue
		}
		// top-level set operators make the threshold ambiguous
		if isIdentStart(r) && (i == 0 || !isIdentChar(runes[i-1])) {
			j := i
			for j < len(runes) && isIdentChar(runes[j]) {
				j++
			}
			word := strings.ToLower(string(runes[i:j]))
			switch word {
			case "and", "or", "unless":
				return Comparison{}, fmt.Errorf("expression uses top-level %q; pass the single comparison you want to tune with --expr", word)
			}
			i = j - 1
			continue
		}
		next := rune(0)
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		switch {
		case (r == '>' || r == '<' || r == '=' || r == '!') && next == '=':
			hits = append(hits, hit{i, string([]rune{r, next})})
			i++
		case r == '>' || r == '<':
			hits = append(hits, hit{i, string(r)})
		}
	}
	if quote != 0 || depth != 0 {
		return Comparison{}, fmt.Errorf("unbalanced quotes or brackets in expression")
	}
	if len(hits) == 0 {
		return Comparison{}, fmt.Errorf("no top-level comparison (>, <, >=, <=, ==, !=) found in expression")
	}
	if len(hits) > 1 {
		return Comparison{}, fmt.Errorf("expected one top-level comparison, found %d", len(hits))
	}

	h := hits[0]
	lhs := strings.TrimSpace(string(runes[:h.pos]))
	rhs := strings.TrimSpace(string(runes[h.pos+len([]rune(h.op)):]))
	if strings.HasPrefix(strings.ToLower(rhs), "bool") {
		return Comparison{}, fmt.Errorf("`bool` comparisons are not supported")
	}

	if v, ok := parseNumber(rhs); ok {
		if lhs == "" {
			return Comparison{}, fmt.Errorf("missing query on the left of %q", h.op)
		}
		return Comparison{Query: lhs, Op: h.op, Threshold: v}, nil
	}
	if v, ok := parseNumber(lhs); ok {
		if rhs == "" {
			return Comparison{}, fmt.Errorf("missing query on the right of %q", h.op)
		}
		return Comparison{Query: rhs, Op: flipOp[h.op], Threshold: v}, nil
	}
	return Comparison{}, fmt.Errorf("one side of %q must be a number literal to sweep the threshold (got %q vs %q)", h.op, lhs, rhs)
}

func parseNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	s = strings.ReplaceAll(s, "_", "")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func isIdentStart(r rune) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isIdentChar(r rune) bool {
	return isIdentStart(r) || (r >= '0' && r <= '9') || r == ':'
}
