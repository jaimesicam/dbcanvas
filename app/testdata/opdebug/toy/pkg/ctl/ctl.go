package ctl

import (
	"errors"
	"fmt"
	"time"

	"github.com/percona/toy/internal/controller"
)

type Spec struct {
	Size  int32
	Pause bool
	Names []string
}
type CR struct {
	Name string
	Spec Spec
	Env  map[string]string
}
type R struct{ N int }

func (r *R) Reconcile(req controller.Request) (res controller.Result, err error) {
	r.N++
	cr := &CR{Name: req.Name, Spec: Spec{Size: 3, Names: []string{"a", "b"}}, Env: map[string]string{"k": "v", "password": "hunter2"}}
	if e := r.users(cr); e != nil {
		return res, e
	}
	total := r.deploy(cr)
	res.RequeueAfter = 5 * time.Second
	if total > 1000000 {
		fmt.Println(total)
	}
	if r.N%7 == 0 {
		return res, errors.New("every seventh fails")
	}
	return res, nil
}

func (r *R) users(cr *CR) error { return broken(r.N) }

func (r *R) deploy(cr *CR) int {
	sum := 0
	for i := range cr.Spec.Names {
		sum += i + int(cr.Spec.Size)
	}
	return sum
}
