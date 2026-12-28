package rule

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// serverFields are written only by the server, so a client body naming one is refused with its own sentence.
var serverFields = map[string]bool{"id": true, "status": true, "hook_id": true, "secret": true, "digest": true, "rotated_at": true}

// UnknownMemberSentence refuses an unknown member by its 1-based position in its object, the %d.
const UnknownMemberSentence = "Field %d of this object is not part of a rule"

// ServerFields are the member names only the server writes in a rule, sorted.
//
//deadset:ignore DS1102 -- internal/botfile's test holds a Bot file to it: no name only the server writes gets into one
func ServerFields() []string { return slices.Sorted(maps.Keys(serverFields)) }

// Decode reads a client's rule spec, refusing every server-held and mistyped field at its own path and every
// unknown one at its object's path by position, all at once. A spec it answers with no error still needs Validate.
func Decode(data []byte) (Spec, []FieldError) {
	var errs errList
	if !json.Valid(data) || !utf8.Valid(data) {
		errs.add("", "This is not a rule")
		return Spec{}, errs
	}
	checkShape(data, reflect.TypeFor[Spec](), "", errs.add)
	if len(errs) > 0 {
		return Spec{}, errs
	}
	var spec Spec
	if err := json.Unmarshal(data, &spec); err != nil {
		errs.add("", "This is not a rule")
		return Spec{}, errs
	}
	return spec, nil
}

func checkShape(raw json.RawMessage, typ reflect.Type, path string, add addFunc) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return
	}
	switch typ.Kind() {
	case reflect.Pointer:
		checkShape(raw, typ.Elem(), path, add)
	case reflect.Struct:
		checkObject(raw, typ, path, add)
	case reflect.Slice:
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			add(path, "This must be a list")
			return
		}
		for i, item := range items {
			checkShape(item, typ.Elem(), fmt.Sprintf("%s[%d]", path, i), add)
		}
	default:
		if err := json.Unmarshal(raw, reflect.New(typ).Interface()); err != nil {
			add(path, kindSentence(typ.Kind()))
		}
	}
}

func checkObject(raw json.RawMessage, typ reflect.Type, path string, add addFunc) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		add(path, "This must be an object")
		return
	}
	names := make(map[string]reflect.Type, typ.NumField())
	var order []string
	for f := range typ.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.IsExported() && name != "" && name != "-" {
			names[name] = f.Type
			order = append(order, name)
		}
	}
	// An unknown member is the client's own text, so it is named by its position in the object, never by its key.
	for i, k := range memberKeys(raw) {
		switch {
		case names[k] != nil:
		case serverFields[k]:
			add(joinPath(path, k), "The server writes this field")
		default:
			add(path, fmt.Sprintf(UnknownMemberSentence, i+1), KindUnknownMember)
		}
	}
	for _, name := range order {
		if v, ok := obj[name]; ok {
			checkShape(v, names[name], joinPath(path, name), add)
		}
	}
}

// memberKeys lists raw's member keys in source order, one entry per member; raw is a valid JSON object.
func memberKeys(raw json.RawMessage) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return keys
		}
		key, _ := tok.(string)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return keys
		}
		keys = append(keys, key)
	}
	return keys
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func kindSentence(k reflect.Kind) string {
	switch k {
	case reflect.String:
		return "This must be text"
	case reflect.Bool:
		return "This must be true or false"
	default:
		return "This must be a whole number"
	}
}
