package main

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The API reference names every field of the session, wait and cost readings, and its examples are
// of these shapes.
func TestDexReadingsDocumented(t *testing.T) {
	b, err := os.ReadFile("../docs/API_REFERENCE.md")
	if err != nil {
		t.Skip("the docs are not here")
	}
	_, sec, ok := strings.Cut(string(b), "\n### Session, wait and cost readings\n")
	if !ok {
		t.Fatal("the section is gone")
	}
	sec, _, _ = strings.Cut(sec, "\n## ")
	examples := regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(sec, -1)
	tables := regexp.MustCompile("(?s)```json\n.*?```").ReplaceAllString(sec, "")
	parts := strings.Split(tables, "\n**A ")
	if len(examples) != 3 || len(parts) != 4 {
		t.Fatal(len(examples), len(parts))
	}
	var fields func(typ reflect.Type, seen map[reflect.Type]bool, out map[string]bool)
	fields = func(typ reflect.Type, seen map[reflect.Type]bool, out map[string]bool) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] || !strings.HasPrefix(typ.Name(), "dex") {
			return
		}
		seen[typ] = true
		for i := 0; i < typ.NumField(); i++ {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			if name != "" && name != "-" {
				out[name] = true
				fields(typ.Field(i).Type, seen, out)
			}
		}
	}
	for i, x := range []struct {
		name string
		is   []any
	}{{"session", []any{&dexSessInfo{}}}, {"wait", []any{&dexWaitView{}, &dexWaitSummary{}}}, {"cost", []any{&dexCost{}}}} {
		out := map[string]bool{}
		for _, v := range x.is {
			fields(reflect.TypeOf(v), map[reflect.Type]bool{}, out)
		}
		for f := range out {
			if !strings.Contains(parts[i+1], "`"+f+"`") {
				t.Errorf("%s: the field %s is not described", x.name, f)
			}
		}
		text := examples[i][1]
		if x.name == "wait" {
			var w struct{ View json.RawMessage }
			_ = json.Unmarshal([]byte(text), &w)
			text = string(w.View)
		}
		d := json.NewDecoder(strings.NewReader(text))
		d.DisallowUnknownFields()
		if err := d.Decode(x.is[0]); err != nil {
			t.Errorf("%s: the example does not fit: %v", x.name, err)
		}
	}
}
