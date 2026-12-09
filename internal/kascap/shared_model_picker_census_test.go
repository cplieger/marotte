package kascap

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// pickerForModelOptionBody is the method's body after `pickerForModelOption(){`, as tokens: "" is any name, "$x" a
// name that must repeat wherever $x does. The declaring branch is `{hidden:[],order:e.order}`.
var pickerForModelOptionBody = strings.Fields(`if ( ! this . "" ( ) ) return $unset ;
	let $e = this . modelPicker . current ( ) ;
	return this . resolvedCapabilities . sharedModelPicker ? { hidden : [ ] , order : $e . order } : $e }`)

// unsetModelPicker is the picker the method returns with the model_picker experiment off.
var unsetModelPicker = strings.Fields(`{ hidden : [ ] , order : [ ] }`)

// declaringPicker checks that src's one pickerForModelOption method hides no model from a client declaring
// sharedModelPicker, and none from any client with the experiment off: the unset picker's one assignment is
// unsetModelPicker, ending the expression, and the method's return is its only other use, so nothing writes it.
func declaringPicker(src string) error {
	s, err := lexScope(src)
	if err != nil {
		return fmt.Errorf("the source does not lex as JavaScript (%w)", err)
	}
	var heads []int
	for i := 0; i+3 < len(s.toks); i++ {
		if s.toks[i].kind == jsName && s.toks[i].text == "pickerForModelOption" && !s.isMember(i) &&
			s.toks[i+1].is("(") && s.toks[i+2].is(")") && s.toks[i+3].is("{") {
			heads = append(heads, i+4)
		}
	}
	if len(heads) != 1 {
		return fmt.Errorf("found %d pickerForModelOption methods, want exactly 1", len(heads))
	}
	names, err := s.matchTokens(heads[0], pickerForModelOptionBody)
	if err != nil {
		return fmt.Errorf("pickerForModelOption: %w", err)
	}
	unset := names["$unset"]
	ret := heads[0] + slices.Index(pickerForModelOptionBody, "$unset")
	init, err := s.onlyAssignment(unset, ret)
	if err != nil {
		return err
	}
	if _, err := s.matchTokens(init, unsetModelPicker); err != nil {
		return fmt.Errorf("%s, the picker with the experiment off: %w", unset, err)
	}
	if after := init + len(unsetModelPicker); after < len(s.toks) && !s.toks[after].is(",") &&
		!s.toks[after].is(";") && !s.toks[after].is("}") {
		return fmt.Errorf("%s, the picker with the experiment off: %q continues the expression after %s",
			unset, s.toks[after].text, strings.Join(unsetModelPicker, ""))
	}
	for _, i := range s.bindingUses(unset, ret) {
		if !s.assignedOrDeclared(i) && !s.handedOn(i) {
			return fmt.Errorf("%s, the picker with the experiment off: a use at token %d may change it", unset, i)
		}
	}
	return s.noPickerListWrites()
}

// handedOn reports whether the name at i is read whole as `return u`, a conditional's last branch `:u;`, a class
// field's initializer or `this.m(u)`: shapes that neither write the object nor give it to a callee that is not its
// holder. Writes after it is handed on are noPickerListWrites's.
func (s *jsScope) handedOn(i int) bool {
	if i < 1 || i+1 >= len(s.toks) {
		return false
	}
	prev, next := s.toks[i-1], s.toks[i+1]
	ends := next.is(";") || next.is("}")
	switch {
	case prev.kind == jsName && prev.text == "return" && !s.isMember(i-1):
		return ends
	case prev.is(":"):
		return next.is(";")
	case prev.is("=") && i >= 3:
		field := s.toks[i-2].kind == jsName && !s.isMember(i-2) &&
			(s.toks[i-3].is(";") || s.toks[i-3].is("{") || s.toks[i-3].is("}"))
		return ends && field && s.classBody(s.parent[i])
	case prev.is("(") && i >= 4:
		return next.is(")") && s.toks[i-2].kind == jsName && s.toks[i-3].is(".") && s.toks[i-4].text == "this"
	}
	return false
}

// classBody reports whether the `{` at open is the body of `class`, `class N`, `class extends M` or
// `class N extends M`.
func (s *jsScope) classBody(open int) bool {
	if open < 1 || !s.toks[open].is("{") {
		return false
	}
	j := open - 1
	if j >= 2 && s.toks[j].kind == jsName && s.toks[j-1].text == "extends" {
		j -= 2
	}
	if j >= 1 && s.toks[j].kind == jsName && s.toks[j].text != "class" && s.toks[j-1].text == "class" {
		j--
	}
	return s.toks[j].kind == jsName && s.toks[j].text == "class" && !s.isMember(j)
}

// pickerListMutators are the Array methods that change their receiver.
var pickerListMutators = map[string]bool{
	"copyWithin": true, "fill": true, "pop": true, "push": true,
	"reverse": true, "shift": true, "sort": true, "splice": true, "unshift": true,
}

// noPickerListWrites fails on any write to a `hidden` or `order` member anywhere in the source, on any receiver
// but a bare `this`, whose list of that name is its own field: an assignment to it, to its element or its length,
// or a call of a pickerListMutators method. The unset picker's lists can reach any binding once handed on, so every
// list of those names must stay unwritten. A member set to `void 0` is let through: it puts no list there and
// changes none, so it hides no model (KAS clears a PreTaskExec hook slot's `hidden` that way).
func (s *jsScope) noPickerListWrites() error {
	for i, tok := range s.toks {
		key, end := "", i
		switch {
		case tok.kind == jsName && s.isMember(i):
			key = tok.text
		case tok.is("[") && s.match[i] == i+2:
			if k, ok := jsStaticString(s.toks[i+1]); ok {
				key, end = k, i+2
			}
		}
		if key != "hidden" && key != "order" || i >= 2 && s.toks[i-2].text == "this" && s.toks[i-1].is(".") {
			continue
		}
		if s.writes(end+1) && !s.clearsMember(end+1) {
			return fmt.Errorf("a %s list is changed in place at token %d; the unset picker's lists may be among them",
				key, i)
		}
	}
	return nil
}

// writes reports whether the tokens from j change the value read just before them: `=`, `[...]=`, `.length=` or a
// pickerListMutators call.
func (s *jsScope) writes(j int) bool {
	assigns := func(k int) bool { return k+1 < len(s.toks) && s.toks[k].is("=") && !s.toks[k+1].is("=") }
	switch {
	case j >= len(s.toks):
		return false
	case assigns(j):
		return true
	case s.toks[j].is("[") && s.match[j] > j:
		return assigns(s.match[j] + 1)
	case (s.toks[j].is(".") || s.toks[j].is("?.")) && j+2 < len(s.toks):
		name := s.toks[j+1].text
		return name == "length" && assigns(j+2) || pickerListMutators[name] && s.toks[j+2].is("(")
	}
	return false
}

// clearsMember reports whether the tokens from j are a whole `= void 0` assignment, ended by `,`, `;`, `}` or `)`.
func (s *jsScope) clearsMember(j int) bool {
	if j+3 >= len(s.toks) || !s.toks[j].is("=") || s.toks[j+1].text != "void" || s.toks[j+2].text != "0" {
		return false
	}
	end := s.toks[j+3]
	return end.is(",") || end.is(";") || end.is("}") || end.is(")")
}

// matchTokens matches want from token at, returning the names its $ captures bound.
func (s *jsScope) matchTokens(at int, want []string) (map[string]string, error) {
	names := map[string]string{}
	for k, w := range want {
		if at+k >= len(s.toks) {
			return nil, fmt.Errorf("source ends before %q", w)
		}
		tok := s.toks[at+k]
		switch {
		case w == `""` && tok.kind == jsName:
		case strings.HasPrefix(w, "$") && tok.kind == jsName:
			if bound, ok := names[w]; ok && bound != tok.text {
				return nil, fmt.Errorf("token %d is %q, want %s (%q)", k, tok.text, w, bound)
			}
			names[w] = tok.text
		case tok.text != w || w == `""` || strings.HasPrefix(w, "$"):
			return nil, fmt.Errorf("token %d is %q, want %s", k, tok.text, w)
		}
	}
	return names, nil
}

// TestSharedModelPicker_KeepsEveryModelForADeclaringClient pins the premise of the sharedModelPicker declaration:
// KAS builds every session's Model select from pickerForModelOption, which hides nothing from a declaring client.
// A filtered select would make ModelServed refuse an explicit switch to a hidden model and dropUnservedModel clear
// a saved pick of one, while the initialize goldens stay green.
func TestSharedModelPicker_KeepsEveryModelForADeclaringClient(t *testing.T) {
	forEachBundle(t, func(t *testing.T, b bundle) {
		if err := declaringPicker(b.src); err != nil {
			t.Errorf("%v; re-read how KAS filters the Model select for a sharedModelPicker client", err)
		}
	})
}

func TestDeclaringPicker_ReadsTheDeclaringBranch(t *testing.T) {
	const method = `pickerForModelOption(){if(!this.on())return u;let e=this.modelPicker.current();` +
		`return this.resolvedCapabilities.sharedModelPicker?{hidden:[],order:e.order}:e}`
	cases := []struct {
		name, src string
		ok        bool
	}{
		{"bundle shape", `var u;u={hidden:[],order:[]};class A{` + method + `}`, true},
		{"declaring client filtered", `var u;u={hidden:[],order:[]};class A{` +
			strings.Replace(method, "{hidden:[],order:e.order}", "e", 1) + `}`, false},
		{"other binding returned", `var u;u={hidden:[],order:[]};class A{` +
			strings.Replace(method, "order:e.order", "order:f.order", 1) + `}`, false},
		{"declared with its initializer", `var u={hidden:[],order:[]},v=1;class A{` + method + `}`, true},
		{"experiment off filters", `var u;u={hidden:x,order:[]};class A{` + method + `}`, false},
		{"experiment off picks a later object", `var u;u={hidden:[],order:[]}&&{hidden:["B"],order:[]};class A{` +
			method + `}`, false},
		{"experiment off picks a conditional branch", `var u;u={hidden:[],order:[]}?x:{hidden:["B"],order:[]};` +
			`class A{` + method + `}`, false},
		{"commented-out method", `var u;u={hidden:[],order:[]};/*class A{` + method + `}*/` +
			`class A{pickerForModelOption(){return this.modelPicker.current()}}`, false},
		{"string-held method", `var u;u={hidden:[],order:[]};var s="` + method + `";`, false},
		{"two methods", `var u;u={hidden:[],order:[]};class A{` + method + `}class B{` + method + `}`, false},
		{"experiment off pushes later", `var u;u={hidden:[],order:[]};u.hidden.push("B");class A{` +
			method + `}`, false},
		{"experiment off writes later", `var u;u={hidden:[],order:[]};u.hidden=["B"];class A{` + method + `}`, false},
		{"experiment off writes computed", `var u;u={hidden:[],order:[]};u["hidden"][0]="B";class A{` +
			method + `}`, false},
		{"experiment off handed to a call", `var u;u={hidden:[],order:[]};Object.assign(u,{hidden:["B"]});class A{` +
			method + `}`, false},
		{"experiment off aliased", `var u;u={hidden:[],order:[]};const a=u;a.hidden.push("B");class A{` +
			method + `}`, false},
		{"experiment off placed in an object", `var u;u={hidden:[],order:[]};o={u};class A{` + method + `}`, false},
		{"experiment off placed as an object value", `var u;u={hidden:[],order:[]};o={k:u};class A{` +
			method + `}`, false},
		{"experiment off handed to a holder", `var u;u={hidden:[],order:[]};class H{static{}picker=u;` +
			`forget(){this.hold(u)}hold(e){this.picker=e}}function p(g){let y=g?{hidden:[]}:u;return y}` +
			`class A{` + method + `}`, true},
		{"held picker pushed", `var u;u={hidden:[],order:[]};class H{picker=u;f(){this.picker.hidden.push("B")}}` +
			`class A{` + method + `}`, false},
		{"held picker element written", `var u;u={hidden:[],order:[]};class H{picker=u;f(){this.picker.hidden[0]="B"}}` +
			`class A{` + method + `}`, false},
		{"returned picker emptied", `var u;u={hidden:[],order:[]};f().order.length=0;class A{` + method + `}`, false},
		{"returned picker written computed", `var u;u={hidden:[],order:[]};f()["order"]=["B"];class A{` +
			method + `}`, false},
		{"a list read and copied", `var u;u={hidden:[],order:[]};n=x.hidden.filter(r=>r);n.push("B");` +
			`x.hidden==y;this.order=n;class A{` + method + `}`, true},
		{"a hook slot's hidden cleared", `var u;u={hidden:[],order:[]};p.instruction={key:i},p.hidden=void 0,c="staged";` +
			`d.instruction=d.hidden,d.hidden=void 0;if(r)return r.hidden=void 0,{ready:!0};class A{` + method + `}`, true},
		{"a hidden list replaced through void", `var u;u={hidden:[],order:[]};p.hidden=void 0||["B"];class A{` +
			method + `}`, false},
		{"a hidden element cleared", `var u;u={hidden:[],order:[]};p.hidden[0]=void 0;class A{` + method + `}`, false},
		{"a shadowing parameter writes its own", `var u;u={hidden:[],order:[]};function g(u){u.label="B"}` +
			`class A{` + method + `}`, true},
	}
	for _, tc := range cases {
		if err := declaringPicker(tc.src); (err == nil) != tc.ok {
			t.Errorf("%s: declaringPicker() = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}
