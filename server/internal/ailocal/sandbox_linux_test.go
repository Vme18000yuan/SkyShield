//go:build linux

package ailocal

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestLandlockHandledAccessNegotiation(t *testing.T) {
	if got := landlockHandledAccess(0); got != 0 {
		t.Fatalf("abi 0 = %#x, want 0", got)
	}
	if got := landlockHandledAccess(1); got != (1<<13)-1 {
		t.Fatalf("abi 1 = %#x, want %#x", got, uint64((1<<13)-1))
	}
	if got := landlockHandledAccess(2); got != (1<<14)-1 {
		t.Fatalf("abi 2 = %#x, want %#x", got, uint64((1<<14)-1))
	}
	if got := landlockHandledAccess(3); got != (1<<15)-1 {
		t.Fatalf("abi 3 = %#x, want %#x", got, uint64((1<<15)-1))
	}
	if got := landlockHandledAccess(6); got != (1<<15)-1 {
		t.Fatalf("abi 6 = %#x, want %#x", got, uint64((1<<15)-1))
	}
}

func TestCompatFallbackRequiresExplicitOptInAndUnsupportedKernel(t *testing.T) {
	t.Setenv("TIANQIONG_AI_SANDBOX_FALLBACK", "")
	if allowCompatFallback(unix.ENOSYS) || allowCompatFallback(unix.EOPNOTSUPP) {
		t.Fatal("compat fallback must stay disabled without explicit opt-in")
	}
	t.Setenv("TIANQIONG_AI_SANDBOX_FALLBACK", "compat")
	if !allowCompatFallback(unix.ENOSYS) {
		t.Fatal("expected compat fallback for ENOSYS")
	}
	if !allowCompatFallback(unix.EOPNOTSUPP) {
		t.Fatal("expected compat fallback for EOPNOTSUPP")
	}
	if allowCompatFallback(unix.EPERM) || allowCompatFallback(0) {
		t.Fatal("compat fallback must not trigger on supported kernels or EPERM")
	}
}
