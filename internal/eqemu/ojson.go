package eqemu

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// object is a JSON object that remembers its key order, so a rendered config
// reads exactly like the example it came from.
type object struct {
	keys []string
	vals map[string]any
}

func decodeJSON(data []byte) (*object, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := decodeValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after the JSON document")
	}
	o, ok := v.(*object)
	if !ok {
		return nil, errors.New("the config is not a JSON object")
	}
	return o, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := &object{vals: map[string]any{}}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, errors.New("object key is not a string")
				}
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				if _, dup := o.vals[k]; !dup {
					o.keys = append(o.keys, k)
				}
				o.vals[k] = v
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return o, nil
		case '[':
			var arr []any
			for dec.More() {
				v, err := decodeValue(dec)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			if arr == nil {
				arr = []any{}
			}
			return arr, nil
		}
		return nil, fmt.Errorf("unexpected %v", t)
	default:
		return t, nil // string, json.Number, bool or nil
	}
}

// get walks a dotted path such as "server.world.key".
func (o *object) get(path string) (any, bool) {
	cur := any(o)
	for _, part := range strings.Split(path, ".") {
		obj, ok := cur.(*object)
		if !ok {
			return nil, false
		}
		cur, ok = obj.vals[part]
		if !ok {
			return nil, false
		}
	}
	return cur, true
}

// set replaces a scalar at path, keeping the JSON type the example used: the
// EQEmu loaders read some values as strings and some as numbers.
func (o *object) set(path string, value any) error {
	parts := strings.Split(path, ".")
	cur := o
	for _, part := range parts[:len(parts)-1] {
		next, ok := cur.vals[part].(*object)
		if !ok {
			next = &object{vals: map[string]any{}}
			cur.keys = append(cur.keys, part)
			cur.vals[part] = next
		}
		cur = next
	}
	last := parts[len(parts)-1]
	old, exists := cur.vals[last]
	text := fmt.Sprint(value)
	var nv any
	switch old.(type) {
	case string:
		nv = text
	case json.Number:
		if _, err := json.Number(text).Int64(); err != nil {
			if _, err := json.Number(text).Float64(); err != nil {
				return fmt.Errorf("%s must be a number, got %q", path, text)
			}
		}
		nv = json.Number(text)
	case bool:
		b, ok := value.(bool)
		if !ok {
			switch text {
			case "true":
				b = true
			case "false":
				b = false
			default:
				return fmt.Errorf("%s must be true or false, got %q", path, text)
			}
		}
		nv = b
	default:
		nv = value
	}
	if !exists {
		cur.keys = append(cur.keys, last)
	}
	cur.vals[last] = nv
	return nil
}

func (o *object) encode() ([]byte, error) {
	var b bytes.Buffer
	if err := writeValue(&b, o, 0); err != nil {
		return nil, err
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}

func writeValue(b *bytes.Buffer, v any, depth int) error {
	indent := func(d int) { b.WriteString(strings.Repeat("    ", d)) }
	switch t := v.(type) {
	case *object:
		if len(t.keys) == 0 {
			b.WriteString("{}")
			return nil
		}
		b.WriteString("{\n")
		for i, k := range t.keys {
			indent(depth + 1)
			kb, _ := json.Marshal(k)
			b.Write(kb)
			b.WriteString(": ")
			if err := writeValue(b, t.vals[k], depth+1); err != nil {
				return err
			}
			if i < len(t.keys)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		indent(depth)
		b.WriteByte('}')
	case []any:
		if len(t) == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteString("[\n")
		for i, e := range t {
			indent(depth + 1)
			if err := writeValue(b, e, depth+1); err != nil {
				return err
			}
			if i < len(t)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		indent(depth)
		b.WriteByte(']')
	default:
		enc, err := json.Marshal(t)
		if err != nil {
			return err
		}
		b.Write(enc)
	}
	return nil
}
