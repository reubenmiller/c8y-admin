package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// With a filter, the editor only gets the properties which are shown. The server replaces a whole
// fragment when a part of it changes, so what is hidden must be put back before anything is sent

// whole is true if the filter hides nothing inside
func (n *node) whole() bool {
	if !n.shown {
		return false
	}
	for _, kid := range n.kids {
		if !kid.whole() {
			return false
		}
	}
	return true
}

// shownJSON is the document without what the filter hides
func (n *node) shownJSON() json.RawMessage {
	if n.whole() || !n.container() {
		return n.raw
	}
	if n.kind == '[' {
		var values []json.RawMessage
		for _, kid := range n.shownKids() {
			values = append(values, kid.shownJSON())
		}
		return array(values)
	}
	var list []field
	for _, kid := range n.shownKids() {
		list = append(list, field{kid.name, kid.shownJSON()})
	}
	return object(list)
}

func array(values []json.RawMessage) json.RawMessage {
	return append(append([]byte{'['}, bytes.Join(asBytes(values), []byte{','})...), ']')
}

func asBytes(values []json.RawMessage) [][]byte {
	out := make([][]byte, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

// merge puts the edited text and the hidden properties together. It fails if it isn't clear where
// a hidden property belongs, as it could be lost or end up at the wrong place otherwise
func (n *node) merge(edited json.RawMessage) (json.RawMessage, error) {
	edited = bytes.TrimSpace(edited)
	if n.whole() {
		return edited, nil
	}
	if len(edited) == 0 || edited[0] != n.kind {
		if n.parent == nil {
			return nil, errors.New("the text must be a JSON object: { ... }")
		}
		return nil, fmt.Errorf("%s has hidden properties, so it can't be replaced", n.where())
	}
	if n.kind == '[' {
		return n.mergeArray(edited)
	}
	now, err := fields(edited)
	if err != nil {
		return nil, err
	}
	var merged []field
	known := map[string]bool{}
	for _, kid := range n.kids {
		known[kid.name] = true
		value, ok := find(now, kid.name)
		switch {
		case !kid.shown && ok:
			return nil, fmt.Errorf("%s is there already, but the filter hides it", kid.where())
		case !kid.shown:
			value = kid.raw
		case !ok && kid.whole():
			continue // removed
		case !ok:
			// only the shown part is removed
			value = json.RawMessage("{}")
			if kid.kind == '[' {
				return nil, fmt.Errorf("%s has hidden properties, so it can't be removed", kid.where())
			}
		}
		if kid.shown {
			if value, err = kid.merge(value); err != nil {
				return nil, err
			}
		}
		merged = append(merged, field{kid.name, value})
	}
	for _, f := range now {
		if !known[f.name] {
			merged = append(merged, f)
		}
	}
	return object(merged), nil
}

func (n *node) mergeArray(edited json.RawMessage) (json.RawMessage, error) {
	var now []json.RawMessage
	if err := json.Unmarshal(edited, &now); err != nil {
		return nil, err
	}
	shown := n.shownKids()
	if len(now) != len(shown) {
		return nil, fmt.Errorf("%s has hidden properties, so entries can't be added or removed", n.where())
	}
	if moved(shown, now) {
		return nil, fmt.Errorf("%s has hidden properties, so its entries can't change places", n.where())
	}
	var merged []json.RawMessage
	next := 0
	for _, kid := range n.kids {
		value := kid.raw
		if kid.shown {
			var err error
			if value, err = kid.merge(now[next]); err != nil {
				return nil, err
			}
			next++
		}
		merged = append(merged, value)
	}
	return array(merged), nil
}

// moved is true if the same entries have another order
func moved(before []*node, now []json.RawMessage) bool {
	used := make([]bool, len(before))
	changed := false
	for i, value := range now {
		if sameJSON(before[i].shownJSON(), value) && !used[i] {
			used[i] = true
			continue
		}
		changed = true
		found := false
		for j, kid := range before {
			if !used[j] && sameJSON(kid.shownJSON(), value) {
				used[j], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return changed
}
