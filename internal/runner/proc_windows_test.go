//go:build windows

package runner

import (
	"testing"
	"unsafe"
)

func TestJobObjectExtendedLimitInfoSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(jobObjectExtendedLimitInfo{}); got != 144 {
			t.Fatalf("sizeof(jobObjectExtendedLimitInfo) = %d, want 144 on 64-bit Windows", got)
		}
	}
}

func TestValidateJobNameRejectsTraversal(t *testing.T) {
	bad := []string{"", " ", ".", "..", `..\evil`, "a/b", "a:b", "a*b"}
	for _, name := range bad {
		if err := ValidateJobName(name); err == nil {
			t.Errorf("ValidateJobName(%q) expected error, got nil", name)
		}
	}
	for _, name := range []string{"heartbeat", "daily-backup_01"} {
		if err := ValidateJobName(name); err != nil {
			t.Errorf("ValidateJobName(%q) unexpected error: %v", name, err)
		}
	}
}
