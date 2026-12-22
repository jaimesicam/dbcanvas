package main

import "testing"

// What the server stores as it was sent stays without the tag.
func TestDexTaggedStored(t *testing.T) {
	for stmt, tagged := range map[string]bool{
		"CREATE TRIGGER a AFTER INSERT ON t FOR EACH ROW SET @a = 1":         false,
		"create definer = `root`@`%` procedure p() select 1":                 false,
		"CREATE DEFINER=CURRENT_USER() FUNCTION f() RETURNS int RETURN 1":    false,
		"-- note\nCREATE OR REPLACE DEFINER='a b'@'%' EVENT e ON SCHEDULE …": false,
		"/* note */ ALTER DEFINER=a@localhost EVENT e DO SELECT 1":           false,
		"/*!50003 CREATE*/ /*!50017 DEFINER=`a`@`b`*/ TRIGGER x …":           false,
		"CREATE AGGREGATE FUNCTION f(x int) RETURNS int BEGIN END":           false,
		"CREATE TABLE trigger_log (a int)":                                   true,
		"CREATE TABLE event (a int)":                                         true,
		"SELECT 'create procedure'":                                          true,
		"DROP TRIGGER a":                                                     true,
		"/*!40101 SET a = 1 */":                                              true,
	} {
		if got := dexTagged(stmt, "x") != stmt; got != tagged {
			t.Errorf("%s: tagged %v", stmt, got)
		}
	}
}
