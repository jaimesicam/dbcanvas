package main

import (
	"github.com/percona/toy/internal/controller"
	"github.com/percona/toy/pkg/ctl"
)

func main() {
	r := &ctl.R{}
	c := &controller.Controller[controller.Request]{Do: r.Reconcile}
	c.Start([]controller.Request{{NamespacedName: controller.NamespacedName{Namespace: "default", Name: "one"}}, {NamespacedName: controller.NamespacedName{Namespace: "default", Name: "two"}}})
}
