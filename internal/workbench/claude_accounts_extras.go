package workbench

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Item 7: claude-accounts.json has no version field, and a Go struct drops
// the fields it does not know when the registry is saved again. A newer (or
// differently built) Cage may have written fields this one cannot read; they
// must survive untouched and only be reported. Only the top level and each
// account object are covered; nested objects are rewritten as before.
//
// A registry without unknown fields is saved byte for byte as before.

type claudeRegistryExtras struct {
	top      map[string]json.RawMessage
	accounts map[string]map[string]json.RawMessage // by account ID
}

// jsonFieldNames lists a struct's JSON member names, lower-cased:
// encoding/json matches names without regard to case.
func jsonFieldNames(t reflect.Type) map[string]bool {
	names := map[string]bool{}
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		names[strings.ToLower(name)] = true
	}
	return names
}

var (
	claudeListFields    = jsonFieldNames(reflect.TypeFor[claudeAccountList]())
	claudeAccountFields = jsonFieldNames(reflect.TypeFor[claudeAccount]())
)

// unknownJSONFields returns the members of a JSON object that a struct with
// these field names would drop.
func unknownJSONFields(raw json.RawMessage, known map[string]bool) map[string]json.RawMessage {
	var members map[string]json.RawMessage
	if json.Unmarshal(raw, &members) != nil {
		return nil
	}
	var out map[string]json.RawMessage
	for name, value := range members {
		if known[strings.ToLower(name)] {
			continue
		}
		if out == nil {
			out = map[string]json.RawMessage{}
		}
		out[name] = value
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// captureExtras records the unknown members of a registry that has already
// been decoded into list. Accounts are matched by their ID.
func (list *claudeAccountList) captureExtras(data []byte) {
	list.extras = claudeRegistryExtras{}
	var shape struct {
		Accounts []json.RawMessage `json:"accounts"`
	}
	if json.Unmarshal(data, &shape) != nil {
		return
	}
	list.extras.top = unknownJSONFields(data, claudeListFields)
	for _, raw := range shape.Accounts {
		var id struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &id) != nil || id.ID == "" {
			continue
		}
		if extra := unknownJSONFields(raw, claudeAccountFields); extra != nil {
			if list.extras.accounts == nil {
				list.extras.accounts = map[string]map[string]json.RawMessage{}
			}
			list.extras.accounts[id.ID] = extra
		}
	}
}

// unknownFields names the preserved members for the warning, as
// "field" (top level) or "account #N: field".
func (list claudeAccountList) unknownFields() []string {
	out := sortedKeys(list.extras.top)
	for _, a := range list.Accounts {
		for _, name := range sortedKeys(list.extras.accounts[a.ID]) {
			out = append(out, "#"+strconv.FormatUint(uint64(a.Number), 10)+" "+name)
		}
	}
	return out
}

// appendMembers adds members to the end of an encoded JSON object.
func appendMembers(object []byte, members map[string]json.RawMessage) ([]byte, error) {
	if len(members) == 0 {
		return object, nil
	}
	object = bytes.TrimRight(object, " \n")
	if len(object) < 2 || object[len(object)-1] != '}' {
		return nil, errInvalidRegistryObject
	}
	var b bytes.Buffer
	b.Write(object[:len(object)-1])
	empty := bytes.Equal(bytes.TrimSpace(object[1:len(object)-1]), nil)
	for _, name := range sortedKeys(members) {
		if !empty {
			b.WriteByte(',')
		}
		empty = false
		key, _ := json.Marshal(name)
		b.Write(key)
		b.WriteByte(':')
		b.Write(members[name])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

type claudeRegistryError string

func (e claudeRegistryError) Error() string { return string(e) }

const errInvalidRegistryObject = claudeRegistryError("Claude 账号设置未保存，请检查配置目录权限和磁盘空间")

// wire is what saveClaudeAccounts writes: the list itself when nothing is
// unknown (unchanged output), otherwise the same members with the unknown
// ones appended. An account deleted since loading takes its members along.
func (list claudeAccountList) wire() (any, error) {
	if len(list.extras.top) == 0 && len(list.extras.accounts) == 0 {
		return list, nil
	}
	type plainList claudeAccountList // no methods, same fields
	accounts := make([]json.RawMessage, len(list.Accounts))
	for i, a := range list.Accounts {
		data, err := json.Marshal(a)
		if err != nil {
			return nil, err
		}
		if data, err = appendMembers(data, list.extras.accounts[a.ID]); err != nil {
			return nil, err
		}
		accounts[i] = data
	}
	// The outer Accounts field is shallower and wins over the embedded one.
	data, err := json.Marshal(struct {
		plainList
		Accounts []json.RawMessage `json:"accounts"`
	}{plainList(list), accounts})
	if err != nil {
		return nil, err
	}
	if data, err = appendMembers(data, list.extras.top); err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}
