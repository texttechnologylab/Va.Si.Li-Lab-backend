package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
)

// Kind is the JSON type a payload field must have.
type Kind int

const (
	String Kind = iota
	Bool
	Int
	Number
	Vec3         // {"x","y","z"} numbers, as Unity's JsonUtility writes a Vector3
	Vec2         // {"x","y"} numbers (Vector2)
	Quat         // {"x","y","z","w"} numbers
	UUID         // lowercase hyphenated UUID string
	OptionalUUID // a UUID, or "" for none
	Array
	JSONObject // a string holding a JSON object, for payloads the server doesn't know (misc.event)
)

// Schema lists every field of a channel payload. Payloads must have exactly these fields.
type Schema map[string]Kind

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsUUID reports whether s is a UUID in the protocol's form (lowercase, hyphenated).
func IsUUID(s string) bool { return uuidPattern.MatchString(s) }

// Validate checks that data is an object with exactly the schema's fields, each of the right kind.
func (s Schema) Validate(data json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("data must be a JSON object")
	}

	for _, name := range sortedKeys(s) {
		raw, ok := fields[name]
		if !ok {
			return fmt.Errorf("missing field %q", name)
		}
		if err := checkKind(s[name], raw); err != nil {
			return fmt.Errorf("field %q: %v", name, err)
		}
	}
	for _, name := range sortedKeys(fields) {
		if _, ok := s[name]; !ok {
			return fmt.Errorf("unexpected field %q", name)
		}
	}
	return nil
}

func checkKind(kind Kind, raw json.RawMessage) error {
	raw = bytes.TrimSpace(raw)
	switch kind {
	case String:
		if len(raw) == 0 || raw[0] != '"' {
			return fmt.Errorf("must be a string")
		}
	case Bool:
		if s := string(raw); s != "true" && s != "false" {
			return fmt.Errorf("must be true or false")
		}
	case Int:
		if _, err := strconv.ParseInt(string(raw), 10, 64); err != nil {
			return fmt.Errorf("must be an integer")
		}
	case Number:
		if !isNumber(raw) {
			return fmt.Errorf("must be a number")
		}
	case Vec3:
		return checkComponents(raw, "x", "y", "z")
	case Vec2:
		return checkComponents(raw, "x", "y")
	case Quat:
		return checkComponents(raw, "x", "y", "z", "w")
	case UUID:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || !IsUUID(s) {
			return fmt.Errorf("must be a lowercase UUID")
		}
	case OptionalUUID:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || (s != "" && !IsUUID(s)) {
			return fmt.Errorf(`must be a lowercase UUID or ""`)
		}
	case Array:
		if len(raw) == 0 || raw[0] != '[' {
			return fmt.Errorf("must be an array")
		}
	case JSONObject:
		var s string
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &s) != nil || json.Unmarshal([]byte(s), &object) != nil || object == nil {
			return fmt.Errorf("must be a string holding a JSON object")
		}
	default:
		return fmt.Errorf("unknown kind %d", kind)
	}
	return nil
}

func checkComponents(raw json.RawMessage, names ...string) error {
	var components map[string]json.RawMessage
	if err := json.Unmarshal(raw, &components); err != nil || len(components) != len(names) {
		return fmt.Errorf("must be an object with exactly %v", names)
	}
	for _, name := range names {
		value, ok := components[name]
		if !ok || !isNumber(bytes.TrimSpace(value)) {
			return fmt.Errorf("component %q must be a number", name)
		}
	}
	return nil
}

func isNumber(raw []byte) bool {
	if len(raw) == 0 || !(raw[0] == '-' || (raw[0] >= '0' && raw[0] <= '9')) {
		return false
	}
	_, err := strconv.ParseFloat(string(raw), 64)
	return err == nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
