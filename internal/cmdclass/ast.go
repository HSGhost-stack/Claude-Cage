package cmdclass

import (
	"encoding/json"
	"sort"
)

// node is one element of PowerShell's syntax tree as the parser script
// writes it: "t" is the type's name, "x" the source text, and the rest the
// element's properties.
type node map[string]any

func decodeAST(raw json.RawMessage) (node, error) {
	var root node
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	return root, nil
}

func asNode(v any) node {
	if m, ok := v.(map[string]any); ok {
		return node(m)
	}
	if n, ok := v.(node); ok {
		return n
	}
	return nil
}

func (n node) t() string {
	if n == nil {
		return ""
	}
	s, _ := n["t"].(string)
	return s
}

func (n node) x() string {
	if n == nil {
		return ""
	}
	s, _ := n["x"].(string)
	return s
}

func (n node) n(key string) node {
	if n == nil {
		return nil
	}
	return asNode(n[key])
}

func (n node) s(key string) string {
	if n == nil {
		return ""
	}
	s, _ := n[key].(string)
	return s
}

func (n node) b(key string) bool {
	if n == nil {
		return false
	}
	v, _ := n[key].(bool)
	return v
}

func (n node) list(key string) []node {
	if n == nil {
		return nil
	}
	items, _ := n[key].([]any)
	out := make([]node, 0, len(items))
	for _, item := range items {
		if child := asNode(item); child != nil {
			out = append(out, child)
		}
	}
	return out
}

// children are the elements directly under n, in a fixed order: lists keep
// their order, properties are taken by name. complete is false when the
// parser left out something that should have been an element: what it
// hides cannot be checked.
func (n node) children() (out []node, complete bool) {
	if n == nil {
		return nil, true
	}
	complete = true
	keys := make([]string, 0, len(n))
	for key := range n {
		if key != "t" && key != "x" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var add func(v any, inList bool)
	add = func(v any, inList bool) {
		switch value := v.(type) {
		case nil:
			if inList {
				complete = false
			}
		case map[string]any:
			child := node(value)
			if child.t() == "Tuple" {
				add(value["Item1"], false)
				add(value["Item2"], false)
				return
			}
			if child.t() == "TypeName" || child.t() == "VariablePath" {
				return
			}
			out = append(out, child)
		case []any:
			for _, item := range value {
				add(item, true)
			}
		}
	}
	for _, key := range keys {
		add(n[key], false)
	}
	return out, complete
}

// varName is a variable's name without scope, lower-cased, and the drive
// it names, if any (env, function, variable).
func (n node) varName() (name, drive string) {
	path := n.n("VariablePath")
	user := path.s("UserPath")
	drive = path.s("DriveName")
	lower := toLower(user)
	for _, scope := range []string{"script:", "global:", "local:", "private:"} {
		if len(lower) > len(scope) && lower[:len(scope)] == scope {
			lower = lower[len(scope):]
			drive = ""
		}
	}
	if drive != "" {
		lower = lower[min(len(lower), len(drive)+1):]
		drive = toLower(drive)
	}
	return lower, drive
}

func toLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
