//go:build !windows

package tools

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func runWithTimeout[T any](t *testing.T, label string, timeout time.Duration, fn func() T) T {
	t.Helper()
	done := make(chan T, 1)
	go func() {
		done <- fn()
	}()
	select {
	case v := <-done:
		return v
	case <-time.After(timeout):
		t.Fatalf("%s blocked for more than %v", label, timeout)
		var zero T
		return zero
	}
}

func TestReadFileRejectsFIFOWithoutBlocking(t *testing.T) {
	fifoPath := filepath.Join(t.TempDir(), "named.pipe")
	if err := syscall.Mkfifo(fifoPath, 0600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	res := runWithTimeout(t, "read_file on FIFO", time.Second, func() *struct {
		ok  bool
		err string
	} {
		got := runTool(t, "read_file", map[string]any{"path": fifoPath})
		return &struct {
			ok  bool
			err string
		}{ok: got.Success, err: got.Error}
	})
	if res.ok || !strings.Contains(res.err, "仅支持普通文件") {
		t.Fatalf("read_file on FIFO = %+v, want regular file error", res)
	}
}

func TestWriteFileRejectsFIFOWithoutBlocking(t *testing.T) {
	fifoPath := filepath.Join(t.TempDir(), "named.pipe")
	if err := syscall.Mkfifo(fifoPath, 0600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	res := runWithTimeout(t, "write_file on FIFO", time.Second, func() *struct {
		ok  bool
		err string
	} {
		got := runTool(t, "write_file", map[string]any{"path": fifoPath, "content": "data\n"})
		return &struct {
			ok  bool
			err string
		}{ok: got.Success, err: got.Error}
	})
	if res.ok || !strings.Contains(res.err, "仅支持写入普通文件") {
		t.Fatalf("write_file on FIFO = %+v, want regular file error", res)
	}
}

func TestWriteCommitRejectsFIFOReplacementWithoutStallingMutex(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	const initial = "initial\n"
	putToolTestFile(t, target, initial)

	snapshot, err := readWriteSnapshot(target, fileDigest([]byte(initial)), false)
	if err != nil {
		t.Fatalf("readWriteSnapshot: %v", err)
	}

	// 在最终持锁复核前将原普通文件替换为无写入端的命名管道。
	if err := os.Remove(target); err != nil {
		t.Fatalf("remove target: %v", err)
	}
	if err := syscall.Mkfifo(target, 0600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	commitErr := runWithTimeout(t, "snapshot.commit on replaced FIFO", time.Second, func() error {
		_, err := snapshot.commit(t.Context(), target, []byte("updated\n"))
		return err
	})
	if commitErr == nil || !strings.Contains(commitErr.Error(), "仅支持写入普通文件") {
		t.Fatalf("commit on replaced FIFO = %v, want regular file error", commitErr)
	}

	// 确认 fileWriteMu 已释放，后续普通文件写入不会被阻塞。
	other := filepath.Join(dir, "other.txt")
	ok := runWithTimeout(t, "subsequent write_file after FIFO rejection", time.Second, func() bool {
		got := runTool(t, "write_file", map[string]any{
			"path":               other,
			"content":            "after\n",
			"require_not_exists": true,
		})
		return got.Success
	})
	if !ok {
		t.Fatal("subsequent write_file failed after FIFO rejection")
	}
}

func TestOpenRegularFileDescriptorRejectsNonRegularWithoutBlocking(t *testing.T) {
	dir := t.TempDir()

	// 1. 绕过 Lstat 直接打开 FIFO，验证 O_NONBLOCK + f.Stat() 竞态窗口不阻塞。
	fifoPath := filepath.Join(dir, "race.pipe")
	if err := syscall.Mkfifo(fifoPath, 0600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	err := runWithTimeout(t, "openRegularFileDescriptor on FIFO", time.Second, func() error {
		f, _, err := openRegularFileDescriptor(fifoPath)
		if f != nil {
			f.Close()
		}
		return err
	})
	if !errors.Is(err, errNotRegularFile) {
		t.Fatalf("FIFO err = %v, want errNotRegularFile", err)
	}

	// 2. 符号链接应被 O_NOFOLLOW 直接拒绝。
	realFile := filepath.Join(dir, "real.txt")
	putToolTestFile(t, realFile, "hello\n")
	linkPath := filepath.Join(dir, "link.txt")
	if err := os.Symlink(realFile, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	f, _, err := openRegularFileDescriptor(linkPath)
	if f != nil {
		f.Close()
	}
	if !errors.Is(err, errNotRegularFile) {
		t.Fatalf("symlink err = %v, want errNotRegularFile", err)
	}

	// 3. 目录应被拒绝。
	f, _, err = openRegularFileDescriptor(dir)
	if f != nil {
		f.Close()
	}
	if !errors.Is(err, errNotRegularFile) {
		t.Fatalf("dir err = %v, want errNotRegularFile", err)
	}

	// 4. Unix 域套接字应被拒绝且不阻塞。
	sockDir, err := os.MkdirTemp("", "hp-sock-*")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "s.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer ln.Close()
	err = runWithTimeout(t, "openRegularFileDescriptor on unix socket", time.Second, func() error {
		f, _, err := openRegularFileDescriptor(sockPath)
		if f != nil {
			f.Close()
		}
		return err
	})
	if !errors.Is(err, errNotRegularFile) {
		t.Fatalf("socket err = %v, want errNotRegularFile", err)
	}
}
