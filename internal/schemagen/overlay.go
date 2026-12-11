package schemagen

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

//go:embed overlay.json
var overlayJSON []byte

type schemaOverlay struct {
	Descriptions map[string]string   `json:"descriptions,omitempty"`
	Patterns     map[string]string   `json:"patterns,omitempty"`
	Enums        map[string][]string `json:"enums,omitempty"`
}

type overlay map[string]schemaOverlay

func loadOverlay() (overlay, error) {
	var o overlay
	if err := json.Unmarshal(overlayJSON, &o); err != nil {
		return nil, wrapError("parse overlay.json", err)
	}
	return o, nil
}

func applyOverlay(name string, root *node, o overlay) error {
	entry, ok := o[name]
	if !ok {
		return errorf("overlay.json has no entry for %s", name)
	}
	if err := mergeDescriptions(name, root, entry.Descriptions); err != nil {
		return err
	}
	if err := mergePatterns(name, root, entry.Patterns); err != nil {
		return err
	}
	return mergeEnums(name, root, entry.Enums)
}

func mergeDescriptions(name string, root *node, descriptions map[string]string) error {
	for _, pointer := range sortedKeys(descriptions) {
		target, err := overlayTarget(name, root, pointer)
		if err != nil {
			return err
		}
		if err := addDescription(name, pointer, target, descriptions[pointer]); err != nil {
			return err
		}
	}
	return nil
}

func addDescription(name, pointer string, target *node, description string) error {
	for _, m := range target.members {
		if m.key == keyDescription {
			return errorf("overlay %s %q: description already set", name, pointer)
		}
	}
	idx := descriptionIndex(target)
	target.members = slices.Insert(target.members, idx, member{keyDescription, stringNode(description)})
	return nil
}

func mergePatterns(name string, root *node, patterns map[string]string) error {
	for _, pointer := range sortedKeys(patterns) {
		target, err := overlayTarget(name, root, pointer)
		if err != nil {
			return err
		}
		target.members = append(target.members, member{keyPattern, stringNode(patterns[pointer])})
	}
	return nil
}

func mergeEnums(name string, root *node, enums map[string][]string) error {
	for _, pointer := range sortedKeys(enums) {
		target, err := overlayTarget(name, root, pointer)
		if err != nil {
			return err
		}
		if err := addEnum(name, pointer, target, enums[pointer]); err != nil {
			return err
		}
	}
	return nil
}

func addEnum(name, pointer string, target *node, values []string) error {
	if len(values) == 0 {
		return errorf("overlay %s %q: empty enum", name, pointer)
	}
	if err := clearEnumTarget(name, pointer, target); err != nil {
		return err
	}
	target.members = slices.Insert(target.members, enumIndex(target), member{keyEnum, enumValues(values)})
	return nil
}

func clearEnumTarget(name, pointer string, target *node) error {
	kept := target.members[:0]
	for _, m := range target.members {
		switch m.key {
		case keyEnum:
			return errorf("overlay %s %q: enum already set", name, pointer)
		case keyType:
			continue
		}
		kept = append(kept, m)
	}
	target.members = kept
	return nil
}

func enumValues(values []string) *node {
	elems := make([]*node, 0, len(values))
	for _, value := range values {
		if value == typeNull {
			elems = append(elems, nullNode())
			continue
		}
		elems = append(elems, stringNode(value))
	}
	return array(elems...)
}

func enumIndex(n *node) int {
	for i, m := range n.members {
		if m.key == keyDescription {
			return i + 1
		}
	}
	return 0
}

func overlayTarget(name string, root *node, pointer string) (*node, error) {
	target, err := lookupPointer(root, pointer)
	if err != nil {
		return nil, wrapError("overlay "+name+" "+pointer, err)
	}
	if target.kind != kindObject {
		return nil, errorf("overlay %s %q: target is not an object schema", name, pointer)
	}
	return target, nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func descriptionIndex(n *node) int {
	idx := 0
	for i, m := range n.members {
		switch m.key {
		case keySchema, keyID, keyTitle:
			idx = i + 1
		}
	}
	return idx
}

func lookupPointer(root *node, pointer string) (*node, error) {
	if pointer == "" {
		return root, nil
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, errorf("pointer must start with /")
	}
	cur := root
	for raw := range strings.SplitSeq(pointer[1:], "/") {
		segment := strings.ReplaceAll(strings.ReplaceAll(raw, "~1", "/"), "~0", "~")
		var err error
		cur, err = childNode(cur, segment)
		if err != nil {
			return nil, err
		}
	}
	return cur, nil
}

func childNode(n *node, segment string) (*node, error) {
	switch n.kind {
	case kindObject:
		return objectChild(n, segment)
	case kindArray:
		return arrayChild(n, segment)
	case kindString, kindNumber, kindBool, kindNull:
		return nil, errorf("cannot descend into %v", n.kind)
	}
	return nil, errorf("cannot descend into %v", n.kind)
}

func objectChild(n *node, segment string) (*node, error) {
	for _, m := range n.members {
		if m.key == segment {
			return m.value, nil
		}
	}
	return nil, errorf("no member %q", segment)
}

func arrayChild(n *node, segment string) (*node, error) {
	idx, err := strconv.Atoi(segment)
	if err != nil {
		return nil, errorf("array segment %q is not an index", segment)
	}
	if idx < 0 || idx >= len(n.elems) {
		return nil, errorf("array index %d out of range", idx)
	}
	return n.elems[idx], nil
}
