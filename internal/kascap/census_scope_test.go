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
	if got, want := flagHelperKeys(src), []string{"configurationState", "environmentChanges", "newFlag"}; !slices.Equal(got, want) {
		t.Errorf("flagHelperKeys = %v, want %v", got, want)
	}
}

// The 3.8.0 experiment-gate shape: the resolver reads the settingKey of each gate in the array it loops over, so a
// gate the factory builds outside that array is read by nothing, and the key may sit beside other members.
func TestGateSettingKeys_ReadsEachGateTheResolverLoopsOver(t *testing.T) {
	src := `a(Ryr,"defineExperimentGate");iel=Ryr({settingKey:"vibeToDefaultV2Routing"}),kel=Ryr({wireKey:"w",settingKey:"extraMember"}),` +
		`uel=Ryr({settingKey:"unusedGate"}),Iyr=[iel,kel];` +
		`Q({settingKey:"decoy"});function D8t(t){let e={};for(let n of Iyr){let r=AH(t.settings,n.settingKey),i=r??n.resolve()}}`
	if got, want := gateSettingKeys(t, src), []string{"extraMember", "vibeToDefaultV2Routing"}; !slices.Equal(got, want) {
		t.Errorf("gateSettingKeys = %v, want %v", got, want)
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
	if got, want := aliasedMetaKeys(src), []string{"checksAutoApprovals", "hooks", "mcpApps"}; !slices.Equal(got, want) {
		t.Errorf("aliasedMetaKeys = %v, want %v", got, want)
	}
}
