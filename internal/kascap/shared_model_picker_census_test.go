package kascap

import (
	"fmt"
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
// unsetModelPicker, ending the expression.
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
	init, err := s.onlyAssignment(unset, heads[0])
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
	return nil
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
	}
	for _, tc := range cases {
		if err := declaringPicker(tc.src); (err == nil) != tc.ok {
			t.Errorf("%s: declaringPicker() = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}
