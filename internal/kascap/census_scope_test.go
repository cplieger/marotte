package kascap

import (
	"slices"
	"testing"
)

// A later `r` parameter outside the binding's block is a different variable,
// the 2.26.1 _kiro/memory/* handler table shape. The template literal before
// the binding also pins that a `${` brace is skipped, and an arrow rebinding `r` inside the block names no key.
func TestInitScopeKeys_IgnoresAShadowingParameterPastTheBindingsBlock(t *testing.T) {
	src := "class A{async initialize(t){w.info(`${x}`);let r=t.clientCapabilities?._meta?.kiro;r?.hooks;l.map(r=>r.decoy);}" +
		"h={\"_kiro/memory/list\":t=>this.c(t,r=>Promise.resolve(r.list(t)))}}"
	got := initScopeKeys(t, src)
	if want := []string{"hooks"}; !slices.Equal(got, want) {
		t.Errorf("initScopeKeys(%q) = %v, want %v", src, got, want)
	}
}

// Two binding sites, the 2.27.0 shape: each contributes its own reads.
func TestInitScopeKeys_ReadsEveryBindingSite(t *testing.T) {
	src := "function c(e){let t=e.clientCapabilities?._meta?.kiro;return t.configurationState===!0}" +
		"class A{async initialize(t){let r=t.clientCapabilities?._meta?.kiro;r?.hooks;}}"
	got := initScopeKeys(t, src)
	if want := []string{"configurationState", "hooks"}; !slices.Equal(got, want) {
		t.Errorf("initScopeKeys(%q) = %v, want %v", src, got, want)
	}
}

// A key read through the generic computed-member resolver, the 2.27.0
// backgroundExecution shape, with and without a fallback argument, and with a receiver that is itself a call.
func TestComputedResolverKeys_ReadsTheLiteralKeyAtEachCallSite(t *testing.T) {
	src := `function VZe(e,t,r){return e.data[t]?.enabled??r}` +
		`let C=VZe(m,"backgroundExecution"),u=VZe(a,'other',r?.other),v=VZe(g(t),"called");`
	got := computedResolverKeys(t, src)
	if want := []string{"backgroundExecution", "called", "other"}; !slices.Equal(got, want) {
		t.Errorf("computedResolverKeys(%q) = %v, want %v", src, got, want)
	}
}

// A key read through a flag helper taking the key as a parameter, the 3.8.0 declaresKiroFlag shape; a
// look-alike whose Reflect.get reads another local names no key, and a receiver that is itself a call is read past.
func TestFlagHelperKeys_ReadsTheLiteralKeyAtEachCallSite(t *testing.T) {
	src := `function Pxr(t,e){let n=t.clientCapabilities?._meta?.kiro;return n!==null&&typeof n=="object"&&Reflect.get(n,e)===!0}` +
		`function Ixr(t){return Pxr(t,"configurationState")}function Its(t){return Pxr(t,"environmentChanges")}` +
		`function Q(t,e){let n=t.clientCapabilities?._meta?.kiro;return n!==null&&typeof n=="object"&&Reflect.get(o,e)===!0}` +
		`function R(t){return Q(t,"decoy")}function S(){return Pxr(getRequest(),"newFlag")}`
	if got, want := flagHelperKeys(t, src), []string{"configurationState", "environmentChanges", "newFlag"}; !slices.Equal(got, want) {
		t.Errorf("flagHelperKeys = %v, want %v", got, want)
	}
}

// The literal-call reader reads JavaScript tokens: a comma in a regex or a paren in a comment splits nothing, an
// optional call, a template key, an escaped key and a call inside a template expression are read, and a call spelled
// inside a string or a comment is none.
func TestLiteralArgKeys_ReadsTheCallsTheCodeMakes(t *testing.T) {
	src := "function flag(t,e){}" +
		`flag(/,/.test(s),"regexComma");flag(r/* ) */,"commentParen");flag?.(r,"optionalCall");` +
		"flag(r,`template`);flag(r,\"\\u0065scaped\");o.flag(r,'method');x=`${flag(r,\"inTemplate\")}`;" +
		`y='flag(r,"ghost")';notflag(r,"other");flag(r,"not-ident");flag(r,"a"+b);` + "flag(r,`a${b}`);" +
		"// flag(r,\"lineComment\")\n" + `z=a/b/flag(r,"afterDivision")`
	want := []string{"afterDivision", "commentParen", "escaped", "inTemplate", "method", "optionalCall", "regexComma", "template"}
	if got := literalArgKeys(t, src, "flag", 1); !slices.Equal(got, want) {
		t.Errorf("literalArgKeys(%q) = %v, want %v", src, got, want)
	}
}

// A source the lexer cannot end is an error, since a lost place reads strings and comments as code; a regex holding
// a slash in its class, a template expression and a keyword-headed regex lex whole.
func TestLexJS_ReportsASourceItCannotEnd(t *testing.T) {
	for _, src := range []string{"f(`a${b", "a={", `x="open`, "/* open", "a)", "x=/open", "f(a]"} {
		if err := lexJS(src, func(jsToken) {}); err == nil {
			t.Errorf("lexJS(%q) = nil, want an error", src)
		}
	}
	src := "a=/[/]/.test(`${b}`);if(x)/}/.test(y);return/(/g"
	var regexes []string
	if err := lexJS(src, func(tok jsToken) {
		if tok.kind == jsRegex {
			regexes = append(regexes, tok.text)
		}
	}); err != nil {
		t.Fatalf("lexJS(%q) = %v, want nil", src, err)
	}
	if want := []string{"/[/]/", "/}/", "/(/g"}; !slices.Equal(regexes, want) {
		t.Errorf("lexJS(%q) regexes = %v, want %v", src, regexes, want)
	}
}

// The lexical context decides what a token is, each case beside an ordinary call: a `/` after an object literal's or
// a function expression's `}` divides, also inside a template substitution, while one after a block opens a regex; an
// escaped identifier names its decoded name; a CR, a line separator, a string's CRLF continuation and a no-break
// space end what they end; a `/` after a for or for await head's `of`, or after its `)`, opens a regex, while one
// after `of` anywhere else divides.
func TestLiteralArgKeys_ReadsTheCallsTheLexicalContextMakes(t *testing.T) {
	src := `flag(r,"plain");let q={} / flag(r,"afterObject") / 2;h=function(){} / flag(r,"afterFunction") / 2;` +
		"s=`${ {} / flag(r,\"inSubstitution\") / 2 }`;if(a){}/flag(r,\"ghostRegex\")/.test(s);" +
		`fl\u0061g(r,"escapedName");` + "// c\rflag(r,\"afterCR\");// c\u2028flag(r,\"afterLS\");" +
		"v=\"a\\\r\nb\";flag(r,\"afterContinuation\");x;\u00a0flag(r,\"afterNBSP\");" +
		`for(const m of /flag(r,"ghostOfOperand")/.exec(s)||[]){}for(const[k]of/flag(r,"ghostOfPattern")/g);` +
		`async function g(){for await(const m of /flag(r,"ghostAwaitOf")/g){}for await(x of y)/flag(r,"ghostAwaitHead")/.test(s)}` +
		`z=of/flag(r,"ofDivides")/2;w=a.of/flag(r,"memberOfDivides")/2`
	want := []string{
		"afterCR", "afterContinuation", "afterFunction", "afterLS", "afterNBSP", "afterObject", "escapedName",
		"inSubstitution", "memberOfDivides", "ofDivides", "plain",
	}
	if got := literalArgKeys(t, src, "flag", 1); !slices.Equal(got, want) {
		t.Errorf("literalArgKeys(%q) = %v, want %v", src, got, want)
	}
}

// What the lexer cannot read for certain is an error beside an ordinary call: an HTML-like comment, a comment in a
// script and code in a module; a `/` after a `}` that may close a block or an object, or after an `of` that may be a
// for head's keyword or a name; an escape or a character no identifier holds.
func TestLexJS_RejectsWhatItCannotReadForCertain(t *testing.T) {
	for _, src := range []string{
		"flag(r,\"plain\");<!-- flag(r,\"ghost\")",
		"flag(r,\"plain\");\n  --> flag(r,\"ghost\")",
		`flag(r,"plain");class A{}/flag(r,"x")/2`,
		`flag(r,"plain");l:{}/flag(r,"x")/2`,
		`flag(r,"plain");fl\x61g(r,"x")`,
		`flag(r,"plain");fl\u006(r,"x")`,
		"flag(r,\"plain\");x\u2192flag(r,\"x\")",
		`flag(r,"plain");for(var x in of/flag(r,"x")/2);`,
	} {
		if err := lexJS(src, func(jsToken) {}); err == nil {
			t.Errorf("lexJS(%q) = nil, want an error", src)
		}
	}
	for _, src := range []string{"a-->b;flag(r,\"plain\")", "a<!b;flag(r,\"plain\")"} {
		if err := lexJS(src, func(jsToken) {}); err != nil {
			t.Errorf("lexJS(%q) = %v, want nil", src, err)
		}
	}
}

// The 3.8.0 experiment-gate shape: the resolver reads the settingKey of each gate in the array it loops over, so a
// gate the factory builds outside that array is read by nothing, and the key may sit beside other members. Only the
// gate object's own property counts, under a quoted name too, never a nested object's.
func TestGateSettingKeys_ReadsEachGateTheResolverLoopsOver(t *testing.T) {
	src := `a(Ryr,"defineExperimentGate");iel=Ryr({settingKey:"vibeToDefaultV2Routing"}),kel=Ryr({wireKey:"w",0:1,get g(){},async*h(){},settingKey:"extraMember",}),` +
		`nel=Ryr({meta:{settingKey:"decoy"},"settingKey":"real"}),qel=Ryr({["setting\x4bey"]:'computed',f(){return{settingKey:"inner"}}}),` +
		`uel=Ryr({settingKey:"unusedGate"}),Iyr=[iel,kel,nel,qel];` +
		`Q({settingKey:"decoy"});function D8t(t){let e={};for(let n of Iyr){let r=AH(t.settings,n.settingKey),i=r??n.resolve()}}`
	if got, want := gateSettingKeys(t, src), []string{"computed", "extraMember", "real", "vibeToDefaultV2Routing"}; !slices.Equal(got, want) {
		t.Errorf("gateSettingKeys = %v, want %v", got, want)
	}
}

// A later property overwrites an earlier one at runtime, so beside a static settingKey a computed key the census cannot
// resolve, and a shorthand, method or accessor named settingKey, fail the gate.
func TestGateOwnSettingKey_RejectsAPropertyThatMayOverwriteIt(t *testing.T) {
	for _, obj := range []string{
		`{settingKey:"old",[k]:"real"}`,
		`{settingKey:"old",["setting"+"Key"]:"real"}`,
		"{settingKey:\"old\",[`${k}`]:\"real\"}",
		`{settingKey:"old",settingKey}`,
		`{settingKey:"old",settingKey(){}}`,
		`{settingKey:"old",get settingKey(){return"real"}}`,
	} {
		if got, err := gateOwnSettingKey(obj); err == nil {
			t.Errorf("gateOwnSettingKey(%q) = %q, want an error", obj, got)
		}
	}
}

// An expression around the object literal can pass the factory another object, so the literal must be the call's
// whole argument.
func TestGateCallSettingKey_RejectsAnArgumentWiderThanTheObject(t *testing.T) {
	for _, call := range []string{
		`F({settingKey:"old"} && {settingKey:"real"})`,
		`F({settingKey:"old"}||x)`,
		`F({settingKey:"old"},{settingKey:"real"})`,
		`F(({settingKey:"old"},{settingKey:"real"}))`,
		`F(x||{settingKey:"old"})`,
		`F({settingKey:"old"}`,
	} {
		if got, err := gateCallSettingKey(call, len("F(")); err == nil {
			t.Errorf("gateCallSettingKey(%q) = %q, want an error", call, got)
		}
	}
	if got, err := gateCallSettingKey(`F({settingKey:"real"})`, len("F(")); err != nil || got != "real" {
		t.Errorf("gateCallSettingKey = %q, %v; want real", got, err)
	}
}

// The session builder's shape: a destructured clientMeta member renamed to a local is read in the binding's
// block; an object literal passing clientMeta on, a read of the same name past the block, and a read inside a nested
// function, catch or loop that rebinds the name, name no key.
func TestAliasedMetaKeys_ReadsTheDestructuredLocal(t *testing.T) {
	src := `function Aya(t){let{homeDir:_,clientMeta:x,capabilities:C}=t;items.map(x=>x.decoy);items.map((a,x)=>x.decoy2,x.mcpApps);` +
		`try{}catch(x){x.decoy3}for(let x of y){x.decoy4}function g(b,x){return x.decoy5}k={m(x){x.decoy6}};{let x=1;x.decoy7}` +
		`return f({checksAutoApprovals:x?.checksAutoApprovals===!0,h:x.hooks})}` +
		`function B(t){return g({clientMeta:x,y:x.decoy})}function C(x){return x.outside}`
	if got, want := aliasedMetaKeys(t, src), []string{"checksAutoApprovals", "hooks", "mcpApps"}; !slices.Equal(got, want) {
		t.Errorf("aliasedMetaKeys = %v, want %v", got, want)
	}
}

// A nested var binds its whole function, a class static block included, so it hides the local past the block,
// the loop head or the catch clause that holds it; a default in the parameter list still reads the outer local.
func TestAliasedMetaKeys_ANestedVarHidesTheLocalInItsWholeFunction(t *testing.T) {
	src := `function A(t){let{clientMeta:x}=t;function inner(){if(ok){var x={}}return x.decoy}` +
		`items.map(()=>{for(var x of y){}return x.decoy2});class K{static{if(a){var x}x.decoy3}}` +
		`function h(b=x.init){try{}catch(e){var x}return x.decoy4}items.map(async()=>{for await(var x of ys){}return x.decoy5});` +
		`async function m(){for await(const q of ys){var x}return x.decoy6}async function n(){for await(var[x]of ys);x.decoy7}` +
		`return x.real}`
	if got, want := aliasedMetaKeys(t, src), []string{"init", "real"}; !slices.Equal(got, want) {
		t.Errorf("aliasedMetaKeys(%q) = %v, want %v", src, got, want)
	}
}

// A read resolves its receiver to the binding it names: a parameter default or a renamed destructuring member
// references the outer local without binding it, a member or a string spelled like a read is none, a static computed
// member is a read, and a block's let hides the local in the whole block.
func TestAliasedMetaKeys_ResolvesTheReceiverToItsBinding(t *testing.T) {
	src := `function A(t){let{clientMeta:x}=t;items.map((y=x)=>x.real);obj.x.decoy;s="x.ghost";x?.["actual"];x[` + "`templ`" + `];` +
		`items.map(({k:x})=>x.decoy2);items.map(({x:k})=>x.kept);items.map(([,x=1])=>x.decoy3);items.map((a,b=x.init)=>a);` +
		`for(const[a=x.loopInit]of y){}{x.decoy4;let x=1}async function g(){for await(const[a=x.awaitInit]of ys){}for await(const x of ys){x.decoy5}}}`
	want := []string{"actual", "awaitInit", "init", "kept", "loopInit", "real", "templ"}
	if got := aliasedMetaKeys(t, src); !slices.Equal(got, want) {
		t.Errorf("aliasedMetaKeys(%q) = %v, want %v", src, got, want)
	}
}
