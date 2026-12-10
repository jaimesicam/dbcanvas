package main

import (
	"reflect"
	"testing"
)

func TestDatagenByteSizes(t *testing.T) {
	for in, want := range map[string]int64{"500MiB": 500 << 20, "5GiB": 5 << 30, "2G": 2 << 30, "1.5 gib": 3 << 29, "1048576": 1 << 20, "64k": 64 << 10} {
		if got, err := parseByteSize(in); err != nil || got != want {
			t.Errorf("%s: %d %v, want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "lots", "-1G", "0"} {
		if _, err := parseByteSize(bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

// datagen's flags go anywhere among its arguments, as the other commands' do.
func TestDatagenFillArguments(t *testing.T) {
	fs := cmdFlags("datagen fill")
	pos, err := parseInterspersed(fs, []string{"lab", "--rows", "5000", "ps-01", "shop.orders", "--until-size", "2GiB", "--wait"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pos, []string{"lab", "ps-01", "shop.orders"}) || flagInt(fs, "rows") != 5000 ||
		flagString(fs, "until-size") != "2GiB" || !flagBool(fs, "wait") {
		t.Fatalf("%v rows=%d size=%s wait=%v", pos, flagInt(fs, "rows"), flagString(fs, "until-size"), flagBool(fs, "wait"))
	}
	fs = cmdFlags("datagen run")
	pos, err = parseInterspersed(fs, []string{"lab", "ps-01", "--scenario", "library", "--scale", "0.5", "--recreate"})
	if err != nil || len(pos) != 2 || flagString(fs, "scenario") != "library" || flagString(fs, "scale") != "0.5" || !flagBool(fs, "recreate") {
		t.Fatalf("%v %v", pos, err)
	}
}

// A MongoDB field's default configuration keeps its nesting and leaves _id to the server.
func TestDatagenMongoDefaults(t *testing.T) {
	col := dgColumn{Name: "addr", UDT: "object", Generator: "auto", Fields: []dgColumn{{Name: "city", UDT: "string", Generator: "city"}}}
	got := mongoCLICol(col, true)
	if len(got.Fields) != 1 || got.Fields[0].Generator != "city" || got.Skip {
		t.Fatalf("%+v", got)
	}
	if !mongoCLICol(dgColumn{Name: "_id", UDT: "objectId"}, true).Skip || mongoCLICol(dgColumn{Name: "_id", UDT: "objectId"}, false).Skip {
		t.Fatal("only the top-level _id is skipped")
	}
}
