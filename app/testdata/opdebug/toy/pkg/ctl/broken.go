package ctl

import (
	"fmt"
	"os"
)

// broken panics now and then when it is asked to, and recovers, as controller-runtime does.
func broken(n int) error {
	if n%5 != 0 || os.Getenv("TOY_PANIC") == "" {
		return nil
	}
	defer func() { recover() }()
	var no *CR
	fmt.Println(no.Name)
	return nil
}
