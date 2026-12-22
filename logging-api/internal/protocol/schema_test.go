package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

var kindFields = []struct {
	name  string
	kind  Kind
	valid string
	bad   string
}{
	{"s", String, `"x"`, `1`},
	{"b", Bool, `true`, `"true"`},
	{"i", Int, `-3`, `2.5`},
	{"n", Number, `1.5`, `"1"`},
	{"v", Vec3, `{"x":1,"y":2,"z":3.5}`, `{"x":1,"y":2}`},
	{"t", Vec2, `{"x":0.5,"y":-1.0}`, `{"x":1,"y":2,"z":3}`},
	{"q", Quat, `{"x":0,"y":0,"z":0,"w":1}`, `{"x":0,"y":0,"z":0}`},
	{"u", UUID, `"00000000-0000-0000-0000-000000000000"`, `"nope"`},
	{"o", OptionalUUID, `""`, `"nope"`},
	{"a", Array, `[1,{"k":2}]`, `{}`},
}

func payload(replace string) json.RawMessage {
	parts := make([]string, 0, len(kindFields))
	for _, f := range kindFields {
		value := f.valid
		if f.name == replace {
			value = f.bad
		}
		parts = append(parts, `"`+f.name+`":`+value)
	}
	return json.RawMessage("{" + strings.Join(parts, ",") + "}")
}

func TestSchema_Kinds(t *testing.T) {
	schema := Schema{}
	for _, f := range kindFields {
		schema[f.name] = f.kind
	}

	if err := schema.Validate(payload("")); err != nil {
		t.Fatalf("valid payload rejected: %v", err)
	}
	for _, f := range kindFields {
		err := schema.Validate(payload(f.name))
		if err == nil || !strings.Contains(err.Error(), `"`+f.name+`"`) {
			t.Errorf("%s: expected error naming the field, got %v", f.name, err)
		}
	}
}

func TestSchema_OptionalUUIDAcceptsAUUID(t *testing.T) {
	if err := (Schema{"o": OptionalUUID}).Validate(json.RawMessage(`{"o":"7a1c2a9e-0000-4000-8000-000000000001"}`)); err != nil {
		t.Fatal(err)
	}
}

func TestSchema_IntAcceptsLargeIntegers(t *testing.T) {
	if err := (Schema{"i": Int}).Validate(json.RawMessage(`{"i":1761134400123456789}`)); err != nil {
		t.Fatal(err)
	}
}

func TestSchema_Vec3RejectsExtraComponents(t *testing.T) {
	if err := (Schema{"v": Vec3}).Validate(json.RawMessage(`{"v":{"x":1,"y":2,"z":3,"w":4}}`)); err == nil {
		t.Fatal("expected error")
	}
}

func TestSchema_MissingAndExtraFields(t *testing.T) {
	schema := Schema{"a": Int}
	if err := schema.Validate(json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), `"a"`) {
		t.Errorf("missing field: %v", err)
	}
	if err := schema.Validate(json.RawMessage(`{"a":1,"b":2}`)); err == nil || !strings.Contains(err.Error(), `"b"`) {
		t.Errorf("extra field: %v", err)
	}
}
