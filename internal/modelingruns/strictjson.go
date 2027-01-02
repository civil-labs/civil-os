package modelingruns

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// encoding/json ignores unknown keys, keeps the last of a repeated key and
// matches names in any case. The format allows none of that, so JSON is read
// into a tree that keeps every key as written.

type jsonMember struct {
	key   string
	value any
}

type (
	jsonObject []jsonMember
	jsonArray  []any // of jsonObject, jsonArray, string, json.Number, bool or nil
)

// parseJSON reads one JSON value.
func parseJSON(data []byte) (any, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("isn't valid UTF-8")
	}
	// This also limits how deep values nest, which the recursion below relies on.
	var raw json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("isn't valid JSON: %w", err)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return readValue(d)
}

func readValue(d *json.Decoder) (any, error) {
	tok, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		obj := jsonObject{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			v, err := readValue(d)
			if err != nil {
				return nil, err
			}
			obj = append(obj, jsonMember{key.(string), v})
		}
		_, err := d.Token()
		return obj, err
	case json.Delim('['):
		arr := jsonArray{}
		for d.More() {
			v, err := readValue(d)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		_, err := d.Token()
		return arr, err
	}
	return tok, nil
}

// jsonFields reads the keys of one object and reports what's wrong with them.
// A key that isn't there reads as null.
type jsonFields struct {
	p      *problems
	path   string
	values map[string]any
}

// fields returns the object's keys, which must be among names. ok is false if
// v isn't an object.
func (p *problems) fields(v any, path string, names ...string) (f jsonFields, ok bool) {
	obj, ok := v.(jsonObject)
	if !ok {
		p.add(path, "must be an object")
		return f, false
	}
	f = jsonFields{p: p, path: path, values: map[string]any{}}
	for _, m := range obj {
		_, repeated := f.values[m.key]
		switch {
		case !slices.Contains(names, m.key):
			p.add(path, "has an unknown key %q", m.key)
		case repeated:
			p.add(path+"."+m.key, "is given more than once")
		default:
			f.values[m.key] = m.value
		}
	}
	return f, true
}

func (f jsonFields) at(key string) string { return f.path + "." + key }

// optionalText reads a string or null. ok is false if it's anything else, or
// can't be used.
func (f jsonFields) optionalText(key string) (s *string, ok bool) {
	v := f.values[key]
	if v == nil {
		return nil, true
	}
	text, isText := v.(string)
	switch {
	case !isText:
		f.p.add(f.at(key), "must be text or null")
	case strings.TrimSpace(text) == "":
		f.p.add(f.at(key), "is empty; use null if there's nothing to say")
	case strings.ContainsRune(text, 0):
		f.p.add(f.at(key), "has a null character") // Postgres can't store one.
	default:
		return &text, true
	}
	return nil, false
}

// text reads a string that's required. ok is false if it isn't there or can't
// be used.
func (f jsonFields) text(key string) (string, bool) {
	s, ok := f.optionalText(key)
	if !ok {
		return "", false
	}
	if s == nil {
		f.p.add(f.at(key), "is required")
		return "", false
	}
	return *s, true
}

// oneOf reads a required string that must be one of values.
func (f jsonFields) oneOf(key string, values ...string) (string, bool) {
	s, ok := f.text(key)
	if ok && !slices.Contains(values, s) {
		f.p.add(f.at(key), "is %q; it must be one of %s", clip(s), strings.Join(values, ", "))
		return "", false
	}
	return s, ok
}

// array reads a list that's required. It may be empty.
func (f jsonFields) array(key string) (jsonArray, bool) {
	v, ok := f.values[key].(jsonArray)
	if !ok {
		f.p.add(f.at(key), "must be a list")
	}
	return v, ok
}

// clip shortens text from an upload for a message.
func clip(s string) string {
	const limit = 60
	if len(s) <= limit {
		return strings.ToValidUTF8(s, "\uFFFD")
	}
	return strings.ToValidUTF8(s[:limit], "") + "..."
}
