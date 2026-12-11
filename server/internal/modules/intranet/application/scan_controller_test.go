package application

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type cancellationControllerStore struct {
	Store
	claimed  atomic.Bool
	expired  atomic.Int32
	stopped  atomic.Bool
	finished chan error
}

func (s *cancellationControllerStore) ClaimScan(context.Context) (*Scan, *Project, error) {
	if s.claimed.Swap(true) {
		return nil, nil, nil
	}
	return &Scan{ID: "fixture"}, &Project{}, nil
}
func (s *cancellationControllerStore) ExpireScans(context.Context) error {
	s.expired.Add(1)
	return nil
}
func (s *cancellationControllerStore) RenewScan(context.Context, Scan, string) (bool, error) {
	return !s.stopped.Load(), nil
}
func (s *cancellationControllerStore) FinishScan(_ context.Context, _ Scan, _ ScanOutput, err error) error {
	s.finished <- err
	return nil
}

type cancellationControllerScanner struct {
	Scanner
	started chan struct{}
	exited  chan struct{}
}

func (s *cancellationControllerScanner) Scan(ctx context.Context, _ Project, _ Scan, _ func(string)) (ScanOutput, error) {
	close(s.started)
	<-ctx.Done()
	close(s.exited)
	return ScanOutput{}, ctx.Err()
}

func TestControllerReconcilesOtherLeasesWhileScanRunsAndStopsRevokedWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &cancellationControllerStore{finished: make(chan error, 1)}
		scanner := &cancellationControllerScanner{started: make(chan struct{}), exited: make(chan struct{})}
		controller := &Controller{Store: store, Scanner: scanner}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		controller.Start(ctx)
		<-scanner.started
		initial := store.expired.Load()
		time.Sleep(21 * time.Second)
		synctest.Wait()
		if store.expired.Load() <= initial {
			t.Fatal("lease reconciliation waited for the active scanner")
		}
		select {
		case <-scanner.exited:
			t.Fatal("live fixture was unexpectedly stopped")
		default:
		}
		store.stopped.Store(true)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		select {
		case err := <-store.finished:
			if !errors.Is(err, context.Canceled) {
				t.Fatal("revoked work did not finish as cancelled", err)
			}
		default:
			t.Fatal("cancelled work did not exit on the next heartbeat")
		}
		cancel()
		synctest.Wait()
		if err := controller.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
}
