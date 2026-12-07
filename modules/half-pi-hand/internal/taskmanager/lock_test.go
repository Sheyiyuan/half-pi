package taskmanager

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func TestTaskDirectoryProcessLock(t *testing.T) {
	const childDir = "HALF_PI_TEST_TASK_LOCK_DIR"
	const taskID = "5555555555555555"
	if dir := os.Getenv(childDir); dir != "" {
		m, err := New(testConfig(dir))
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		if _, err := m.db.Exec(`INSERT INTO tasks (id, tool, approval_digest, args_digest, max_runtime_ms, status, created_at)
			VALUES (?, 'test', 'a', 'b', 1000, ?, ?)`, taskID, protocol.TaskRunning, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(os.Stdout, "task lock acquired")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTaskDirectoryProcessLock$")
	cmd.Env = append(os.Environ(), childDir+"="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	lines := bufio.NewScanner(stdout)
	if !lines.Scan() || lines.Text() != "task lock acquired" {
		t.Fatalf("lock owner did not start: %q, %v", lines.Text(), lines.Err())
	}
	if m, err := New(testConfig(dir)); !errors.Is(err, ErrTaskDirectoryBusy) {
		if m != nil {
			m.Close()
		}
		t.Fatalf("contending process: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("lock owner exited normally")
	}
	reopened, err := New(testConfig(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if task, err := reopened.Status(taskID); err != nil || task.Status != protocol.TaskLost {
		t.Fatalf("recovered task after owner exit: %+v, %v", task, err)
	}
}
