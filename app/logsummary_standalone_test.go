package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// A standalone mongod logs under REPL at every start: its feature compatibility version, and
// the line that says replication is disabled. Neither makes it a replica-set member.
func TestStandaloneMongodIsNotAReplicaSetMember(t *testing.T) {
	attr := func(s string) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	standalone := []lsMongoRecord{
		{Comp: "CONTROL", ID: 4615611, Msg: "MongoDB starting", Attr: attr(`{"pid":481,"port":27017,"host":"psm-01"}`)},
		{Comp: "REPL", ID: 20459, Msg: "Setting featureCompatibilityVersion", Attr: attr(`{"newVersion":"8.3"}`)},
		{Comp: "REPL", ID: 5853300, Msg: "current featureCompatibilityVersion value", Attr: attr(`{"featureCompatibilityVersion":"8.3"}`)},
		{Comp: "REPL", ID: 6015317, Msg: "Setting new configuration state", Attr: attr(`{"newState":"ConfigReplicationDisabled","oldState":"ConfigPreStart"}`)},
		{Comp: "NETWORK", ID: 23015, Msg: "Listening on", Attr: attr(`{"address":"0.0.0.0:27017"}`)},
	}
	if lsSniffMongoRS(standalone) {
		t.Error("a mongod whose replication configuration is disabled was read as a replica-set member")
	}
	member := []lsMongoRecord{
		{Comp: "REPL", ID: 6015317, Msg: "Setting new configuration state", Attr: attr(`{"newState":"ConfigStartingUp","oldState":"ConfigPreStart"}`)},
		{Comp: "REPL", ID: 21358, Msg: "Replica set state transition", Attr: attr(`{"newState":"SECONDARY","oldState":"STARTUP2"}`)},
	}
	if !lsSniffMongoRS(member) {
		t.Error("a member that logs a state transition must still be read as one")
	}
}

// MongoDB's msg is a constant; the row has to carry what the attributes say.
func TestMongoEventCarriesItsAttributes(t *testing.T) {
	var a map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"address":"0.0.0.0:27017","nested":{"x":1},"n":3}`), &a); err != nil {
		t.Fatal(err)
	}
	got := lsMongoAttrText(a)
	if !strings.Contains(got, "address=0.0.0.0:27017") || !strings.Contains(got, "n=3") || strings.Contains(got, "nested") {
		t.Errorf("attributes rendered as %q", got)
	}
	e, keep := lsClassifyMongo(lsMongoRecord{Comp: "NETWORK", ID: 23015, Msg: "Listening on", Attr: a})
	if !keep || !strings.Contains(e.Message, "0.0.0.0:27017") {
		t.Errorf("a Listening on row should say which address: keep=%v message=%q", keep, e.Message)
	}
}
