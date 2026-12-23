package controller

import "time"

type NamespacedName struct{ Namespace, Name string }
type Request struct{ NamespacedName }
type Result struct{ RequeueAfter time.Duration }
type Controller[T comparable] struct{ Do func(T) (Result, error) }

func (c *Controller[T]) reconcileHandler(req T, n int) { c.Do(req) }
func (c *Controller[T]) Start(reqs []T) {
	for i := 0; ; i++ {
		c.reconcileHandler(reqs[i%len(reqs)], i)
		time.Sleep(40 * time.Millisecond)
	}
}
