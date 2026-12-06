package kascap

import (
	"fmt"
	"maps"
	"slices"
	"testing"
)

// scopedReads returns the members read off local in scope, which opens where local is bound, as `local.k`,
// `local?.k`, `local["k"]` or `local?.["k"]`. A read whose receiver a nested parameter, catch clause, loop head or
// nested declaration binds is another variable's. It fails when scope does not lex, which would read strings as code.
func scopedReads(t *testing.T, scope, local string) []string {
	t.Helper()
	s, err := lexScope("{" + scope)
	if err != nil {
		t.Fatalf("the scope binding %s does not lex as JavaScript (%v); fix lexJS, the census reads its keys", local, err)
	}
	hidden := s.shadows(local)
	seen := make(map[string]bool)
	for i, tok := range s.toks {
		if tok.kind != jsName || tok.text != local || s.isMember(i) ||
			slices.ContainsFunc(hidden, func(r [2]int) bool { return i >= r[0] && i <= r[1] }) {
			continue
		}
		if key, ok := s.memberAt(i + 1); ok {
			seen[key] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

// jsScope is a lexed source's tokens with each bracket's partner and each token's innermost open bracket; a
// template's head and tail pair as one bracket.
type jsScope struct {
	toks   []jsToken
	match  []int // the partner of an opener or closer, -1 for any other token
	parent []int // the innermost opener holding the token, -1 at the top
}

func lexScope(src string) (*jsScope, error) {
	s := &jsScope{}
	var stack []int
	err := lexJS(src, func(tok jsToken) {
		i := len(s.toks)
		s.toks = append(s.toks, tok)
		s.match = append(s.match, -1)
		if (tok.is(")") || tok.is("]") || tok.is("}") || tok.kind == jsTemplateTail) && len(stack) > 0 {
			open := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			s.match[open], s.match[i] = i, open
		}
		top := -1
		if len(stack) > 0 {
			top = stack[len(stack)-1]
		}
		s.parent = append(s.parent, top)
		if tok.is("(") || tok.is("[") || tok.is("{") || tok.kind == jsTemplateHead {
			stack = append(stack, i)
		}
	})
	return s, err
}

// isMember reports whether the name at i is a property after `.` or `?.`; a spread's `...` is no member access.
func (s *jsScope) isMember(i int) bool {
	if i == 0 {
		return false
	}
	return s.toks[i-1].is("?.") || s.toks[i-1].is(".") && (i < 2 || !s.toks[i-2].is("."))
}

// memberAt returns the static member a read starting at token j names.
func (s *jsScope) memberAt(j int) (string, bool) {
	toks := s.toks
	if j+1 < len(toks) && (toks[j].is(".") || toks[j].is("?.")) && toks[j+1].kind == jsName {
		return toks[j+1].text, true
	}
	if j < len(toks) && toks[j].is("?.") {
		j++
	}
	if j+2 < len(toks) && toks[j].is("[") && s.match[j] == j+2 {
		return jsStaticString(toks[j+1])
	}
	return "", false
}

// encloses reports whether the bracket opening at open holds token i; open -1 is the whole source.
func (s *jsScope) encloses(open, i int) bool {
	p := s.parent[i]
	for p > open {
		p = s.parent[p]
	}
	return p == open
}

// visibleFunction returns the parameter list's `(` of the one declaration `function name(` that a reference at use
// sees: the innermost block holding both.
func (s *jsScope) visibleFunction(name string, use int) (int, error) {
	var at []int
	block := -2
	for i := 0; i+2 < len(s.toks); i++ {
		if s.toks[i].text != "function" || s.toks[i+1].kind != jsName || s.toks[i+1].text != name ||
			!s.toks[i+2].is("(") || !s.encloses(s.parent[i], use) {
			continue
		}
		switch p := s.parent[i]; {
		case p > block:
			at, block = []int{i + 2}, p
		case p == block:
			at = append(at, i+2)
		}
	}
	if len(at) != 1 {
		return 0, fmt.Errorf("found %d declarations of function %s in scope, want exactly 1", len(at), name)
	}
	return at[0], nil
}

// onlyAssignment returns the value's first token of the one `name=` assignment, declaration or bare, that binds the
// variable a reference at ref reads: one under the same innermost nested binding of name as ref.
func (s *jsScope) onlyAssignment(name string, ref int) (int, error) {
	hidden := s.shadows(name)
	binding := innermostSpan(hidden, ref)
	var at []int
	for i, tok := range s.toks {
		if tok.kind == jsName && tok.text == name && !s.isMember(i) && i+2 < len(s.toks) && s.toks[i+1].is("=") &&
			!s.toks[i+2].is("=") && innermostSpan(hidden, i) == binding {
			at = append(at, i+2)
		}
	}
	if len(at) != 1 {
		return 0, fmt.Errorf("%s: found %d assignments in scope, want exactly 1", name, len(at))
	}
	return at[0], nil
}

// bindingUses returns every token naming the variable a reference at ref reads, outside a member access.
func (s *jsScope) bindingUses(name string, ref int) []int {
	hidden := s.shadows(name)
	binding := innermostSpan(hidden, ref)
	var out []int
	for i, tok := range s.toks {
		if tok.kind == jsName && tok.text == name && !s.isMember(i) && innermostSpan(hidden, i) == binding {
			out = append(out, i)
		}
	}
	return out
}

// assignedOrDeclared reports whether the name at i is an assignment's target or a declarator with no initializer.
func (s *jsScope) assignedOrDeclared(i int) bool {
	rest := s.toks[i+1:]
	return len(rest) >= 2 && rest[0].is("=") && !rest[1].is("=") || s.declaredBare(i)
}

// stringAssignment returns the string name's one assignment in scope at ref holds, failing on any other value.
func (s *jsScope) stringAssignment(name string, ref int) (string, error) {
	v, err := s.onlyAssignment(name, ref)
	if err != nil {
		return "", err
	}
	val, ok := jsStaticString(s.toks[v])
	if end := v + 1; !ok || end < len(s.toks) && !s.toks[end].is(",") && !s.toks[end].is(";") &&
		!s.toks[end].is(")") && !s.toks[end].is("}") {
		return "", fmt.Errorf("%s: assigned %q, not a string", name, s.toks[v].text)
	}
	return val, nil
}

// innermostSpan returns the start of the innermost span holding i, -1 when none does.
func innermostSpan(spans [][2]int, i int) int {
	start := -1
	for _, r := range spans {
		if i >= r[0] && i <= r[1] && r[0] > start {
			start = r[0]
		}
	}
	return start
}

// shadows returns the inclusive token spans over which a nested binding of name hides the outer one.
func (s *jsScope) shadows(name string) [][2]int {
	var out [][2]int
	for i, tok := range s.toks {
		var span [2]int
		ok := false
		switch {
		case tok.kind == jsName && tok.text == name && i+1 < len(s.toks) && s.toks[i+1].is("=>") && !s.isMember(i):
			span, ok = [2]int{i, s.bodyEnd(i+2, true)}, true
		case tok.is(")"):
			span, ok = s.paramScope(i, name)
		case tok.kind == jsName && (tok.text == "let" || tok.text == "const" || tok.text == "var") && !s.isMember(i):
			span, ok = s.declScope(i, name)
		}
		if ok {
			out = append(out, span)
		}
	}
	return out
}

// paramScope returns the span over which the parameter list closing at close binds name: the list and the body of
// its arrow, function, method or catch clause. A default inside the list binds nothing.
func (s *jsScope) paramScope(close int, name string) ([2]int, bool) {
	open := s.match[close]
	if open < 0 || close+1 >= len(s.toks) {
		return [2]int{}, false
	}
	var end int
	switch next := s.toks[close+1]; {
	case next.is("=>"):
		end = s.bodyEnd(close+2, true)
	case next.is("{"):
		if s.forHead(open) {
			return [2]int{}, false
		}
		if open > 0 && s.toks[open-1].kind == jsName {
			switch s.toks[open-1].text {
			case "if", "while", "switch", "with":
				return [2]int{}, false
			}
		}
		end = s.match[close+1]
	default:
		return [2]int{}, false
	}
	var names []string
	for j := open + 1; j < close; j = s.skipToComma(s.pattern(j, close, &names), close) + 1 {
	}
	return [2]int{open, end}, slices.Contains(names, name)
}

// declScope returns the span over which the declaration whose keyword is at i binds name: a let's or const's block
// or the for statement whose head holds it, a var's function body or class static block. A declaration scoped to
// the scope's own outermost block is the binding the scope opens with.
func (s *jsScope) declScope(i int, name string) ([2]int, bool) {
	p := s.parent[i]
	if p <= 0 {
		return [2]int{}, false
	}
	var span [2]int
	head := false
	switch {
	case s.toks[p].is("{"):
		span = [2]int{p, s.match[p]}
	case s.toks[p].is("(") && s.forHead(p):
		span, head = [2]int{p, s.bodyEnd(s.match[p]+1, false)}, true
	default:
		return [2]int{}, false
	}
	if s.toks[i].text == "var" {
		body := s.varScope(p)
		if body <= 0 {
			return [2]int{}, false
		}
		span = [2]int{body, s.match[body]}
	}
	end := s.match[p]
	var names []string
	for j := i + 1; j < end; j++ {
		j = s.pattern(j, end, &names)
		for j < end && !s.toks[j].is(",") && !s.toks[j].is(";") && (!head || !s.loopKeyword(j)) {
			if m := s.match[j]; m > j {
				j = m
			}
			j++
		}
		if j >= end || !s.toks[j].is(",") {
			break
		}
	}
	return span, slices.Contains(names, name)
}

// varScope returns the `{` of the innermost function body or class static block holding the opener p, or a value
// at most 0 when only the scope's own outermost block does.
func (s *jsScope) varScope(p int) int {
	for ; p > 0; p = s.parent[p] {
		if !s.toks[p].is("{") {
			continue
		}
		before := s.toks[p-1]
		if before.is("=>") || before.kind == jsName && before.text == "static" {
			return p
		}
		if open := s.match[p-1]; before.is(")") && open >= 0 && !s.statementHead(open) {
			return p
		}
	}
	return p
}

// statementHead reports whether the `(` at open heads a statement or catch clause, not a parameter list.
func (s *jsScope) statementHead(open int) bool {
	if s.forHead(open) {
		return true
	}
	if open == 0 || s.toks[open-1].kind != jsName {
		return false
	}
	switch s.toks[open-1].text {
	case "if", "while", "switch", "with", "catch":
		return true
	}
	return false
}

// forHead reports whether the `(` at open heads a for statement, `for await` included.
func (s *jsScope) forHead(open int) bool {
	k := open - 1
	if k > 0 && s.toks[k].kind == jsName && s.toks[k].text == "await" && !s.isMember(k) {
		k--
	}
	return k >= 0 && s.toks[k].kind == jsName && s.toks[k].text == "for" && !s.isMember(k)
}

func (s *jsScope) loopKeyword(j int) bool {
	return s.toks[j].kind == jsName && (s.toks[j].text == "of" || s.toks[j].text == "in")
}

// pattern appends the names the binding pattern at j binds and returns the token after it; a default is left to
// the caller.
func (s *jsScope) pattern(j, to int, names *[]string) int {
	for j < to && s.toks[j].is(".") {
		j++
	}
	if j >= to {
		return j
	}
	switch tok := s.toks[j]; {
	case tok.kind == jsName:
		*names = append(*names, tok.text)
		return j + 1
	case tok.is("["):
		end := s.match[j]
		for k := j + 1; k < end; k = s.skipToComma(s.pattern(k, end, names), end) + 1 {
		}
		return end + 1
	case tok.is("{"):
		end := s.match[j]
		for k := j + 1; k < end; k = s.skipToComma(s.property(k, end, names), end) + 1 {
		}
		return end + 1
	}
	return j
}

// property appends the names one object-pattern property at k binds: `...rest`, a shorthand name, or the pattern
// after a plain, quoted or computed key's colon.
func (s *jsScope) property(k, end int, names *[]string) int {
	tok := s.toks[k]
	if tok.is(".") {
		return s.pattern(k, end, names)
	}
	keyEnd := k + 1
	if tok.is("[") {
		keyEnd = s.match[k] + 1
	}
	if keyEnd < end && s.toks[keyEnd].is(":") {
		return s.pattern(keyEnd+1, end, names)
	}
	if tok.kind == jsName {
		*names = append(*names, tok.text)
	}
	return keyEnd
}

// skipToComma returns the first `,` from j at its own bracket depth, or to.
func (s *jsScope) skipToComma(j, to int) int {
	for j < to && !s.toks[j].is(",") {
		if m := s.match[j]; m > j {
			j = m
		}
		j++
	}
	return j
}

// bodyEnd returns the last token of the body or statement starting at start: a block's closer, or the token ending
// an expression, a `;`, an unmatched closer or, for an arrow's expression body (commas), a `,`.
func (s *jsScope) bodyEnd(start int, commas bool) int {
	if start < len(s.toks) && s.toks[start].is("{") {
		return s.match[start]
	}
	for j := start; j < len(s.toks); j++ {
		tok := s.toks[j]
		switch m := s.match[j]; {
		case m > j:
			j = m
		case m >= 0, tok.kind == jsTemplateMiddle, tok.is(";"), commas && tok.is(","):
			return j
		}
	}
	return len(s.toks) - 1
}
