//go:build linux

package tools

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

func startPlatformPTY(cmd *exec.Cmd) (io.ReadWriteCloser, func(), error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("打开 PTY 主端: %w", err)
	}
	slave, err := openPTYSlave(master)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	defer slave.Close()

	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		master.Close()
		return nil, nil, err
	}
	return master, func() { killPTYSession(cmd.Process.Pid) }, nil
}

func openPTYSlave(master *os.File) (*os.File, error) {
	conn, err := master.SyscallConn()
	if err != nil {
		return nil, fmt.Errorf("取得 PTY 主端描述符: %w", err)
	}
	var number uint32
	var ioctlErr syscall.Errno
	if err := conn.Control(func(fd uintptr) {
		_, _, ioctlErr = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCGPTN, uintptr(unsafe.Pointer(&number)))
		if ioctlErr == 0 {
			var unlock int32
			_, _, ioctlErr = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock)))
		}
	}); err != nil {
		return nil, fmt.Errorf("访问 PTY 主端: %w", err)
	}
	if ioctlErr != 0 {
		return nil, fmt.Errorf("查询或解锁 PTY 从端: %w", ioctlErr)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 PTY 从端: %w", err)
	}
	return slave, nil
}

func killPTYSession(sid int) {
	killSessionGroup(sid)
	// 交互 shell 的 job control 可为前台和后台作业分别创建进程组。
	// 进程组仍属于该独立终端的会话，按内核会话 ID 一并清理。
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	groups := make(map[int]struct{})
	session := strconv.Itoa(sid)
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		value := string(stat)
		fields := strings.Fields(value[strings.LastIndexByte(value, ')')+1:])
		if len(fields) < 4 || fields[3] != session {
			continue
		}
		group, err := strconv.Atoi(fields[2])
		if err == nil && group > 0 && group != sid {
			groups[group] = struct{}{}
		}
	}
	for group := range groups {
		killSessionGroup(group)
	}
}
