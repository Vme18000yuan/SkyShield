package application

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type Controller struct {
	Store   Store
	Scanner Scanner
	Log     func(string, error)
	done    chan struct{}
	once    sync.Once
}

func (c *Controller) Start(ctx context.Context) {
	c.once.Do(func() {
		c.done = make(chan struct{})
		go func() {
			defer close(c.done)
			maintenance := make(chan struct{})
			go func() {
				defer close(maintenance)
				c.reconcile(ctx)
			}()
			defer func() { <-maintenance }()
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					scan, p, err := c.Store.ClaimScan(ctx)
					if err != nil {
						c.log("claim intranet scan", err)
						continue
					}
					if scan != nil {
						c.execute(ctx, *p, *scan)
					}
				}
			}
		}()
	})
}

func (c *Controller) reconcile(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := c.Store.ExpireScans(check)
		cancel()
		if err != nil && ctx.Err() == nil {
			c.log("reconcile intranet scan leases", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Controller) Done() <-chan struct{} { return c.done }
func (c *Controller) Wait(ctx context.Context) error {
	if c.done == nil {
		return nil
	}
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *Controller) log(message string, err error) {
	if c.Log != nil {
		c.Log(message, err)
	}
}
func (c *Controller) execute(parent context.Context, p Project, scan Scan) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()
	var mu sync.Mutex
	phase := "启动探测"
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				mu.Lock()
				current := phase
				mu.Unlock()
				check, release := context.WithTimeout(ctx, 5*time.Second)
				ok, e := c.Store.RenewScan(check, scan, current)
				release()
				if e != nil || !ok {
					cancel()
					return
				}
			}
		}
	}()
	out, err := c.Scanner.Scan(ctx, p, scan, func(value string) { mu.Lock(); phase = value; mu.Unlock() })
	cancel()
	<-done
	finish, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	if e := c.Store.FinishScan(finish, scan, out, err); e != nil {
		c.log("persist intranet scan", e)
		// A bad parser result cannot leave a silently completed or stuck task.
		recovery, release := context.WithTimeout(context.Background(), 20*time.Second)
		defer release()
		if retry := c.Store.FinishScan(recovery, scan, ScanOutput{EngineVersion: out.EngineVersion}, fmt.Errorf("结果未完整保存，已保存的证据仍可查看")); retry != nil {
			c.log("finish failed intranet scan", retry)
		}
	}
}
