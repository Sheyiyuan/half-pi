//go:build windows

package taskmanager

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestTaskDirectoryLockRestrictsWindowsDACL(t *testing.T) {
	manager, err := New(testConfig(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	descriptor, err := windows.GetSecurityInfo(windows.Handle(manager.dirLock.Fd()), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := descriptor.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("lock DACL control = %#x, %v", control, err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 || dacl.AceCount > 2 {
		t.Fatalf("lock DACL has invalid entries: %+v, %v", dacl, err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"S-1-5-18": false, user.User.Sid.String(): false}
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != 0 {
			t.Fatalf("unexpected lock DACL entry: %+v", ace.Header)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if _, ok := want[sid]; !ok {
			t.Fatalf("unexpected lock DACL SID: %s", sid)
		}
		want[sid] = true
	}
	for sid, found := range want {
		if !found {
			t.Fatalf("missing lock DACL SID: %s", sid)
		}
	}
}
