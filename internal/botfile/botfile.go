// Package botfile is the Bot file: the one written form of a Bot's setup, which Export downloads, Import reads into
// a draft and the chat store keeps beside each Bot's record as chats/<id>/bot.json. It is pure, and imports of
// marotte's own packages only internal/rule and internal/marotte.
package botfile

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

// The file's format name and the version this build writes and reads in full.
const (
	Format      = "marotte-bot"
	fileVersion = "1.3"
)

// MaxFileBytes bounds a Bot file: Encode never writes more for a Bot bot_save accepts (TestMaxFileBytes).
const MaxFileBytes = 4 << 20

// File is a Bot's setup.
type File struct {
	Format     string      `json:"format"`
	Version    string      `json:"version"`
	Name       string      `json:"name"`
	Goal       string      `json:"goal"`
	Steering   string      `json:"steering,omitempty"`
	Memory     bool        `json:"memory"`
	Model      string      `json:"model"`
	Effort     string      `json:"effort,omitempty"`
	Supervised bool        `json:"supervised"`
	Rules      []RuleEntry `json:"rules"`
}

// RuleEntry is one rule of a File, in the user's order.
type RuleEntry struct {
	ID   string    `json:"id"`
	Spec rule.Spec `json:"spec"`
}

// secretKinds are the trigger kinds that hold a server-held secret, each with the sentence a trigger of the kind
// without the not_exported marker is refused with.
var secretKinds = map[rule.TriggerKind]string{}

// secretMarker is the one value of a trigger's secret member a file holds.
const secretMarker = "not_exported"

// NoticeCode names why an import has something to say about a value of the file.
type NoticeCode string

// The notices an import answers.
const (
	noticeImportedOff NoticeCode = "imported_off"
	NoticeModel       NoticeCode = "model_not_offered"
	NoticeEffort      NoticeCode = "effort_not_offered"
	NoticeSupervised  NoticeCode = "supervised_kept"
	noticeAccount     NoticeCode = "account_not_here"
)

// Notice is one value an import changed, or an account it kept that is not here, at its field's path, with the sentence the page shows beside it.
type Notice struct {
	Field string     `json:"field"`
	Code  NoticeCode `json:"code"`
	Text  string     `json:"text"`
}

// ImportError is one refusal bot_save will answer for the imported file, at its field.
type ImportError struct {
	Field string `json:"field"`
	Error string `json:"error"`
}

// ImportAnswer is an import's 200: the file as the draft takes it, with what was changed and what bot_save will refuse.
type ImportAnswer struct {
	Notices []Notice      `json:"notices"`
	Errors  []ImportError `json:"errors"`
	File    File          `json:"file"`
}

// importedOff are the trigger kinds whose rule an import turns off, each giving the line its notice says for a
// trigger of the kind, or "" for one that widens nothing.
var importedOff = map[rule.TriggerKind]func(*rule.Trigger) string{}

// TurnOffWidening turns off every enabled rule that holds a trigger of an importedOff kind, with a notice at the
// rule's enabled member.
func TurnOffWidening(f *File) []Notice {
	var notices []Notice
	for i := range f.Rules {
		spec := &f.Rules[i].Spec
		if !spec.Enabled {
			continue
		}
		for j := range spec.Triggers {
			widens, ok := importedOff[spec.Triggers[j].Kind]
			if !ok {
				continue
			}
			if line := widens(&spec.Triggers[j]); line != "" {
				spec.Enabled = false
				notices = append(notices, Notice{Field: fmt.Sprintf("rules[%d].enabled", i), Code: noticeImportedOff, Text: line})
				break
			}
		}
	}
	return notices
}

// MissingAccounts answers a notice at each trigger that watches a git account accounts lacks. The trigger stays: it
// works once that account is connected.
func MissingAccounts(f *File, accounts []rule.Account) []Notice {
	var notices []Notice
	for i := range f.Rules {
		for j, t := range f.Rules[i].Spec.Triggers {
			if t.Git == nil || t.Git.Connection == "" ||
				slices.ContainsFunc(accounts, func(a rule.Account) bool { return a.ID == t.Git.Connection }) {
				continue
			}
			_, site, _ := strings.Cut(t.Git.Connection, ":")
			notices = append(notices, Notice{
				Field: fmt.Sprintf("rules[%d].triggers[%d].git.connection", i, j), Code: noticeAccount,
				Text: fmt.Sprintf("This rule watches the account at %s, which this marotte does not have. Connect it under Integrations in Settings, or pick another account.", site),
			})
		}
	}
	return notices
}

// FromRecord is c's setup; c must be a Bot. It copies named members only, so no runtime state or secret reaches it.
func FromRecord(c *marotte.Chat) File {
	rules := make([]RuleEntry, len(c.Bot.Rules))
	for i := range c.Bot.Rules {
		rules[i] = RuleEntry{ID: c.Bot.Rules[i].ID, Spec: c.Bot.Rules[i].Spec}
	}
	return File{
		Format: Format, Version: fileVersion, Name: c.Name, Goal: c.Bot.Goal, Steering: c.Bot.Steering,
		Memory: c.Bot.Memory, Model: c.NextModel(), Effort: c.NextEffort(), Supervised: c.SupervisedMode, Rules: rules,
	}
}

// The encoded shapes, which shadow a spec's and a trigger's first members so the file reads as the golden
// example while a member a later PR adds to rule.Spec or rule.Trigger still reaches it.
type (
	fileOut struct {
		File
		Rules []ruleOut `json:"rules"`
	}
	ruleOut struct {
		ID   string  `json:"id"`
		Spec specOut `json:"spec"`
	}
	specOut struct {
		Name     string       `json:"name"`
		Enabled  bool         `json:"enabled"`
		Prompt   string       `json:"prompt"`
		Triggers []triggerOut `json:"triggers"`
		rule.Spec
	}
	triggerOut struct {
		ID     string           `json:"id"`
		Kind   rule.TriggerKind `json:"kind"`
		Secret string           `json:"secret,omitempty"`
		rule.Trigger
	}
)

// Encode writes f as the file's bytes: two-space indented, HTML characters raw, one setup always the same bytes.
func Encode(f *File) []byte {
	out := fileOut{File: *f, Rules: make([]ruleOut, len(f.Rules))}
	for i := range f.Rules {
		spec := &f.Rules[i].Spec
		s := specOut{Name: spec.Name, Enabled: spec.Enabled, Prompt: spec.Prompt, Spec: *spec}
		// Always a list, as takeSecrets reads a missing one, so a file read and written again keeps its bytes.
		s.Triggers = make([]triggerOut, len(spec.Triggers))
		for j := range spec.Triggers {
			t := &spec.Triggers[j]
			s.Triggers[j] = triggerOut{ID: t.ID, Kind: t.Kind, Trigger: *t}
			if _, ok := secretKinds[t.Kind]; ok {
				s.Triggers[j].Secret = secretMarker
			}
		}
		out.Rules[i] = ruleOut{ID: f.Rules[i].ID, Spec: s}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		// File holds no map, channel, func or float, the only values encoding/json fails on.
		panic("botfile: encode: " + err.Error())
	}
	return b.Bytes()
}

// The decoder's sentences that name no field of their own.
const (
	sentenceNotBotFile = "This is not a Bot file. Export one from a Bot's Advanced page."
	sentenceVersion    = "This must be a version such as 1.0"
	sentenceRepeat     = "This file names one setting twice in the same place. Export the file again, or remove the repeat."
	sentenceNoSecret   = "A Bot file never holds a secret" //nolint:gosec // G101: a refusal's sentence, not a credential
	sentenceMustSet    = "A Bot file must set this"
	sentenceRuleTwice  = "This rule is listed twice"
	sentenceTooLarge   = "This Bot's setup is more than the 1 MB one save holds, so it cannot be created. Remove some rules from the file."
)

var versionRe = regexp.MustCompile(`^(\d{1,3})\.(\d{1,3})$`)

// member is one member of a JSON object, in source order.
type member struct {
	key   string
	value json.RawMessage
}

// memberKind is a top-level member's JSON type.
type memberKind uint8

const (
	memberText memberKind = iota
	memberBool
	memberList
)

// topMembers are a file's members in the table's order, each with its JSON type and whether it is required.
var topMembers = []struct {
	name     string
	kind     memberKind
	required bool
}{
	{"format", memberText, true},
	{"version", memberText, true},
	{"name", memberText, true},
	{"goal", memberText, true},
	{"steering", memberText, false},
	{"memory", memberBool, true},
	{"model", memberText, true},
	{"effort", memberText, false},
	{"supervised", memberBool, true},
	{"rules", memberList, true},
}

// adder records one refusal.
type adder func(path, msg string, kind rule.ErrorKind)

// Decode reads a Bot file, refusing every error of its bytes, format, version, shape and rule ids at its path.
// Its members and rules still need Check.
func Decode(data []byte) (File, []rule.FieldError) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) || !json.Valid(data) {
		return File{}, refuse("", sentenceNotBotFile)
	}
	if !jsontext.Value(data).IsValid(jsontext.AllowInvalidUTF8(true)) {
		return File{}, refuse("", sentenceRepeat)
	}
	ms, ok := members(data)
	top := map[string]json.RawMessage{}
	for _, m := range ms {
		top[m.key] = m.value
	}
	var format string
	if !ok || json.Unmarshal(top["format"], &format) != nil || format != Format {
		return File{}, refuse("", sentenceNotBotFile)
	}
	version, refused := checkVersion(top["version"])
	if refused != nil {
		return File{}, refused
	}
	var errs []rule.FieldError
	add := func(path, msg string, kind rule.ErrorKind) {
		errs = append(errs, rule.FieldError{Field: path, Error: msg, Kind: kind})
	}
	known := map[string]bool{}
	for _, m := range topMembers {
		known[m.name] = true
	}
	unknownMembers(ms, known, "", add)
	f := decodeMembers(top, add)
	f.Version = version
	if len(errs) > 0 {
		return File{}, newerWords(version, errs)
	}
	return f, nil
}

// checkVersion answers raw's version, or the refusal of a version this build does not read.
func checkVersion(raw json.RawMessage) (string, []rule.FieldError) {
	var version string
	_ = json.Unmarshal(raw, &version) // a mistyped version is one that fails the pattern
	major := 0
	if v := versionRe.FindStringSubmatch(version); v != nil {
		major, _ = strconv.Atoi(v[1]) // one to three digits always parse
	}
	switch {
	case major < 1:
		return "", refuse("version", sentenceVersion)
	case major > 1:
		return "", refuse("", fmt.Sprintf("This file was made by a newer marotte (file version %s). Update marotte to import it.", version))
	}
	return version, nil
}

// decodeMembers reads every member but format and version, refusing a required one absent and one mistyped.
func decodeMembers(top map[string]json.RawMessage, add adder) File {
	f := File{Format: Format}
	targets := map[string]any{
		"name": &f.Name, "goal": &f.Goal, "steering": &f.Steering, "memory": &f.Memory,
		"model": &f.Model, "effort": &f.Effort, "supervised": &f.Supervised,
	}
	for _, m := range topMembers {
		raw, present := top[m.name]
		switch {
		case !present || isNull(raw):
			if m.required {
				add(m.name, sentenceMustSet, rule.KindOther)
			}
		case m.name == "format" || m.name == "version":
		case m.name == "rules":
			f.Rules = decodeRules(raw, add)
		case json.Unmarshal(raw, targets[m.name]) != nil:
			add(m.name, kindSentence(m.kind), rule.KindOther)
		}
	}
	return f
}

func refuse(path, msg string) []rule.FieldError { return []rule.FieldError{{Field: path, Error: msg}} }

func decodeRules(raw json.RawMessage, add adder) []RuleEntry {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		add("rules", kindSentence(memberList), rule.KindOther)
		return nil
	}
	out := make([]RuleEntry, 0, len(items))
	seen := map[string]bool{}
	for i, item := range items {
		at := fmt.Sprintf("rules[%d]", i)
		ms, ok := members(item)
		if !ok {
			add(at, "This must be an object", rule.KindOther)
			continue
		}
		unknownMembers(ms, map[string]bool{"id": true, "spec": true}, at, add)
		var e RuleEntry
		var spec json.RawMessage
		for _, m := range ms {
			switch m.key {
			case "id":
				_ = json.Unmarshal(m.value, &e.ID) // a mistyped id fails ValidID below
			case "spec":
				spec = m.value
			}
		}
		switch {
		case !rule.ValidID(e.ID):
			add(at, fmt.Sprintf("A rule's id is 1 to %d letters, digits, - or _", rule.MaxIDLen), rule.KindOther)
		case seen[e.ID]:
			add(at, sentenceRuleTwice, rule.KindOther)
		}
		seen[e.ID] = true
		stripped, removed := takeSecrets(spec, at, add)
		s, specErrs := rule.Decode(stripped)
		for _, se := range specErrs {
			se = pastSecret(se, removed)
			add(joinPath(at, se.Field), se.Error, se.Kind)
		}
		e.Spec = s
		out = append(out, e)
	}
	return out
}

// takeSecrets answers spec with each trigger's secret member removed (takeSecret), and the 0-based position each
// removed secret held, by the trigger's path in the spec. A spec that is not an object holding a list of triggers
// is left for rule.Decode to refuse.
func takeSecrets(spec json.RawMessage, at string, add adder) (stripped json.RawMessage, removed map[string]int) {
	ms, ok := members(spec)
	if !ok {
		return spec, nil
	}
	removed = map[string]int{}
	for i, m := range ms {
		var triggers []json.RawMessage
		if m.key != "triggers" || json.Unmarshal(m.value, &triggers) != nil {
			continue
		}
		for j, t := range triggers {
			field := fmt.Sprintf("triggers[%d]", j)
			var pos int
			triggers[j], pos = takeSecret(t, joinPath(at, field), add)
			if pos >= 0 {
				removed[field] = pos
			}
		}
		ms[i].value = array(triggers)
	}
	return object(ms), removed
}

// pastSecret numbers an unknown member rule.Decode found after a removed secret by its position in the file's own
// trigger, which holds the secret.
func pastSecret(se rule.FieldError, removed map[string]int) rule.FieldError {
	pos, ok := removed[se.Field]
	if !ok || se.Kind != rule.KindUnknownMember {
		return se
	}
	var n int
	if _, err := fmt.Sscanf(se.Error, rule.UnknownMemberSentence, &n); err != nil || n <= pos {
		return se
	}
	se.Error = fmt.Sprintf(rule.UnknownMemberSentence, n+1)
	return se
}

// takeSecret answers trigger without its secret member and the 0-based position it held (-1 with none), refusing
// any but a secret kind's marker and a secret kind without it.
func takeSecret(trigger json.RawMessage, path string, add adder) (stripped json.RawMessage, pos int) {
	ms, ok := members(trigger)
	if !ok {
		return trigger, -1
	}
	var kind rule.TriggerKind
	var secret json.RawMessage
	pos = -1
	kept := ms[:0:0]
	for i, m := range ms {
		switch m.key {
		case "secret":
			secret = m.value
			pos = i
			continue
		case "kind":
			_ = json.Unmarshal(m.value, &kind) // a mistyped kind is rule.Decode's to refuse
		}
		kept = append(kept, m)
	}
	missing, secretKind := secretKinds[kind]
	var value string
	switch {
	case secret == nil && secretKind:
		add(path, missing, rule.KindOther)
	case secret == nil:
	case !secretKind || json.Unmarshal(secret, &value) != nil || value != secretMarker:
		add(path+".secret", sentenceNoSecret, rule.KindOther)
	}
	return object(kept), pos
}

// unknownMembers refuses each member outside known at path, by its position: the key is the file's own text.
func unknownMembers(ms []member, known map[string]bool, path string, add adder) {
	for i, m := range ms {
		if !known[m.key] {
			add(path, fmt.Sprintf("Field %d of this object is not part of a Bot file", i+1), rule.KindUnknownMember)
		}
	}
}

// members lists raw's members in source order; false when raw is not a JSON object.
func members(raw json.RawMessage) ([]member, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	var out []member
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, _ := tok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, false
		}
		out = append(out, member{key: key, value: value})
	}
	return out, true
}

// object writes ms back as one JSON object, in their order.
func object(ms []member) json.RawMessage {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(m.key) // a string always marshals
		b.Write(key)
		b.WriteByte(':')
		b.Write(m.value)
	}
	b.WriteByte('}')
	return b.Bytes()
}

// array writes items back as one JSON list, in their order.
func array(items []json.RawMessage) json.RawMessage {
	out := []byte{'['}
	for i, item := range items {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, item...)
	}
	return append(out, ']')
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

func joinPath(path, field string) string {
	if field == "" {
		return path
	}
	return path + "." + field
}

func kindSentence(kind memberKind) string {
	switch kind {
	case memberBool:
		return "This must be true or false"
	case memberList:
		return "This must be a list"
	case memberText:
	}
	return "This must be text"
}

// newerWords rewrites each refusal a newer minor explains, when version's minor is above this build's: a member or
// value this build does not know, and a value past one of its bounds.
func newerWords(version string, errs []rule.FieldError) []rule.FieldError {
	if !newerMinor(version) {
		return errs
	}
	for i := range errs {
		switch errs[i].Kind {
		case rule.KindUnknownMember, rule.KindUnknownValue:
			errs[i].Error = fmt.Sprintf("This file was made by a newer marotte (%s), and this build does not know this setting", version)
		case rule.KindOverBound:
			errs[i].Error = fmt.Sprintf("This file was made by a newer marotte (%s), which allows more here than this build", version)
		case rule.KindOther:
		}
	}
	return errs
}

func newerMinor(version string) bool {
	_, minor, _ := strings.Cut(version, ".")
	_, ours, _ := strings.Cut(fileVersion, ".")
	n, err := strconv.Atoi(minor)
	o, _ := strconv.Atoi(ours)
	return err == nil && n > o
}

// Check validates f's members and rules through bot_save's own checks, and that one Create Bot can carry it. Its
// errors are bot_save's, at bot_save's paths, after Decode's newer-minor rewrite.
func Check(
	f *File, validateFields func(name, goal, steering, model, effort string) []rule.FieldError,
	validateRule func(rule.Spec) []rule.FieldError,
) []rule.FieldError {
	errs := validateFields(f.Name, f.Goal, f.Steering, f.Model, f.Effort)
	specs := make([]*rule.Spec, len(f.Rules))
	for i := range f.Rules {
		at := fmt.Sprintf("rules[%d]", i)
		for _, e := range validateRule(f.Rules[i].Spec) {
			e.Field = joinPath(at, e.Field)
			errs = append(errs, e)
		}
		specs[i] = &f.Rules[i].Spec
	}
	errs = append(errs, rule.ValidateBot(specs)...)
	errs = append(errs, checkSize(f)...)
	return newerWords(f.Version, errs)
}

func checkSize(f *File) []rule.FieldError {
	if saveBytes(f) > int(httpserver.MaxJSONBody) {
		return refuse("", sentenceTooLarge)
	}
	return nil
}

// The id lengths the client mints (mintRuleID and mintTriggerID in static-src/bot-editor.ts) and the longest chat id
// and base version.
const (
	savedRuleIDLen    = 26
	savedTriggerIDLen = 13
	savedChatID       = "c-00000000000000000000000000000000"
	savedBaseVersion  = 1<<31 - 1
)

// saveCommand and savePayload are the /api/command body the page's Create Bot sends for a file, members as the
// client writes them: steering always, model and effort when set, supervised as the worst case.
type (
	saveCommand struct {
		Type    string      `json:"type"`
		ChatID  string      `json:"chat_id"`
		Payload savePayload `json:"payload"`
	}
	savePayload struct {
		Name        string     `json:"name"`
		Goal        string     `json:"goal"`
		Steering    string     `json:"steering"`
		Model       string     `json:"model,omitempty"`
		Effort      string     `json:"effort,omitempty"`
		Rules       []saveRule `json:"rules"`
		BaseVersion int        `json:"base_version"`
		Memory      bool       `json:"memory"`
		Start       bool       `json:"start"`
		Supervised  bool       `json:"supervised"`
	}
	saveRule struct {
		RuleID string    `json:"rule_id"`
		Spec   rule.Spec `json:"spec"`
	}
)

// saveBytes is the UTF-8 length of the Create Bot body the page sends for f, with the ids it mints in place of the
// file's.
func saveBytes(f *File) int {
	p := savePayload{
		Name: f.Name, Goal: f.Goal, Steering: f.Steering, Model: f.Model, Effort: f.Effort, Memory: f.Memory,
		Supervised: f.Supervised, Start: true, BaseVersion: savedBaseVersion, Rules: make([]saveRule, len(f.Rules)),
	}
	for i := range f.Rules {
		p.Rules[i] = saveRule{RuleID: strings.Repeat("r", savedRuleIDLen), Spec: respell(f.Rules[i].Spec)}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(saveCommand{Type: "bot_save", ChatID: savedChatID, Payload: p}); err != nil {
		panic("botfile: encode: " + err.Error()) // as Encode: no member can fail
	}
	return rawLen(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
}

// respell answers a copy of spec whose trigger ids and references to them have the client's id length.
func respell(spec rule.Spec) rule.Spec {
	id := strings.Repeat("t", savedTriggerIDLen)
	spec.Triggers = append([]rule.Trigger(nil), spec.Triggers...)
	for i := range spec.Triggers {
		spec.Triggers[i].ID = id
	}
	if spec.Condition != nil {
		c := respellCond(*spec.Condition, id)
		spec.Condition = &c
	}
	return spec
}

func respellCond(c rule.Cond, id string) rule.Cond {
	if c.Leaf != nil {
		l := *c.Leaf
		if l.By != nil {
			by := rule.ByLeaf{Triggers: make([]string, len(l.By.Triggers))}
			for i := range by.Triggers {
				by.Triggers[i] = id
			}
			l.By = &by
		}
		if l.Event != nil && l.Event.Trigger != "" {
			ev := *l.Event
			ev.Trigger = id
			l.Event = &ev
		}
		c.Leaf = &l
	}
	children := make([]rule.Cond, len(c.Children))
	for i, child := range c.Children {
		children[i] = respellCond(child, id)
	}
	if c.Children != nil {
		c.Children = children
	}
	return c
}

// rawLen is enc's length with each \u2028 and \u2029 escape counted as the 3 raw bytes JSON.stringify writes.
func rawLen(enc []byte) int {
	n := len(enc)
	for i := 0; i < len(enc); i++ {
		if enc[i] != '\\' {
			continue
		}
		if e := enc[i+1:]; bytes.HasPrefix(e, []byte(`u202`)) && len(e) >= 5 && (e[4] == '8' || e[4] == '9') {
			n -= 3
		}
		i++ // past the escaped character, so an escaped backslash is never read as an escape's start
	}
	return n
}
