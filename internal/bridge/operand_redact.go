package bridge

import (
	"cmp"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/nodeopts"
)

const (
	redactedACPArgs     = "[MAROTTE_KIRO_ACP_ARGS operand]"
	redactedNodeOptions = "[NODE_OPTIONS operand]"
)

// operandRedactor replaces the operator's MAROTTE_KIRO_ACP_ARGS and NODE_OPTIONS operands in a kiro-cli stderr line
// with the variable's marker: kiro-cli and Node quote them back, and no generic redactor can tell an ordinary operand
// from a miswired credential. A nil redactor leaves a line unchanged.
type operandRedactor struct {
	operands []redactedOperand // longest first, so a whole flag goes before the value inside it
}

type redactedOperand struct {
	text, marker string
}

// newOperandRedactor takes each flag whole, its name and its value; nodeOptions is the NODE_OPTIONS value kiro-cli
// runs with, each argument both as written and decoded.
func newOperandRedactor(acpArgs []string, nodeOptions string) *operandRedactor {
	r := &operandRedactor{}
	for _, a := range acpArgs {
		r.addFlag(a, redactedACPArgs)
	}
	decoded, written, err := nodeopts.Tokens(nodeOptions)
	if err == nil {
		for _, a := range slices.Concat(written, decoded) {
			r.addFlag(a, redactedNodeOptions)
		}
	}
	if len(r.operands) == 0 {
		return nil
	}
	slices.SortStableFunc(r.operands, func(a, b redactedOperand) int { return cmp.Compare(len(b.text), len(a.text)) })
	return r
}

func (r *operandRedactor) addFlag(arg, marker string) {
	name, value, _ := strings.Cut(arg, "=")
	for _, s := range []string{arg, name, value, strings.Trim(value, `"`)} {
		if s != "" && !slices.ContainsFunc(r.operands, func(o redactedOperand) bool { return o.text == s }) {
			r.operands = append(r.operands, redactedOperand{text: s, marker: marker})
		}
	}
}

// apply replaces every operand that stands whole in line, bounded by a byte outside [A-Za-z0-9_-] or the line's end.
func (r *operandRedactor) apply(line []byte) []byte {
	if r == nil {
		return line
	}
	var out []byte
	for i := 0; i < len(line); {
		if o, ok := r.matchAt(line, i); ok {
			out = append(out, o.marker...)
			i += len(o.text)
			continue
		}
		out = append(out, line[i])
		i++
	}
	return out
}

func (r *operandRedactor) matchAt(line []byte, i int) (redactedOperand, bool) {
	if i > 0 && isOperandByte(line[i-1]) {
		return redactedOperand{}, false
	}
	for _, o := range r.operands {
		end := i + len(o.text)
		if end <= len(line) && string(line[i:end]) == o.text && (end == len(line) || !isOperandByte(line[end])) {
			return o, true
		}
	}
	return redactedOperand{}, false
}

// trimCutOperand drops a tail that begins an operand, so a line cut short never keeps an operand's head.
func (r *operandRedactor) trimCutOperand(line []byte) []byte {
	if r == nil {
		return line
	}
	// operands is longest first, so no shorter tail can begin one.
	for i := max(0, len(line)-len(r.operands[0].text)+1); i < len(line); i++ {
		if i > 0 && isOperandByte(line[i-1]) {
			continue
		}
		tail := line[i:]
		for _, o := range r.operands {
			if len(tail) < len(o.text) && o.text[:len(tail)] == string(tail) {
				return line[:i]
			}
		}
	}
	return line
}

func isOperandByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}
