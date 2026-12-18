package main

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"
)

func TestQREvConnGone(t *testing.T) {
	for _, e := range []error{sql.ErrConnDone, driver.ErrBadConn, fmt.Errorf("x: %w", sql.ErrConnDone),
		errors.New("sql: connection is already closed"), errors.New("Error 1053 (08S01): Server shutdown in progress"),
		errors.New("invalid connection")} {
		if !qrEvConnGone(e) {
			t.Errorf("%v: want gone", e)
		}
	}
	for _, e := range []error{errors.New("Error 1205: Lock wait timeout exceeded"), errors.New("Error 1146: Table doesn't exist")} {
		if qrEvConnGone(e) {
			t.Errorf("%v: want not gone", e)
		}
	}
	var back qrEvAlreadyBack
	if !errors.As(error(qrEvAlreadyBack{}), &back) {
		t.Error("errors.As")
	}
}
