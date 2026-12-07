//go:build !windows

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
)

func startPilotHands(t *testing.T, binaries testBinaries, fixture processFixture, ready mindReady, builds []delegationBuildFixture) []*testProcess {
	t.Helper()
	image := os.Getenv("HALF_PI_PILOT_DOCKER_IMAGE")
	if image == "" {
		return startDelegationHands(t, binaries, fixture, ready, builds)
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	hostHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	user := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())
	runLabel := "dev.half-pi.pilot-run=" + os.Getenv("HALF_PI_PILOT_DOCKER_RUN_ID")
	caPath := filepath.Join(fixture.home, ".half-pi", "run", "gateway-ca.pem")
	var hands []*testProcess
	for _, build := range builds {
		if err := os.MkdirAll(build.taskDir, 0700); err != nil {
			t.Fatalf("create Hand pilot state: %v", err)
		}
		// Hand 启动时会对配置目录和文件执行 chmod。
		configDir, err := os.MkdirTemp(filepath.Dir(build.config), "pilot-hand-config-")
		if err != nil {
			t.Fatalf("create Hand pilot config directory: %v", err)
		}
		writeHandConfig(t, filepath.Join(configDir, "hand.toml"), ready.HandURL, build.credential, build.workDir, build.taskDir)

		name := "half-pi-pilot-" + protocol.MustNewMsgID()
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = exec.CommandContext(ctx, docker, "rm", "--force", name).Run()
		})
		args := []string{
			"run", "--rm", "--name", name, "--pull=never", "--network=host", "--user", user,
			"--label", runLabel,
			"--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
			"--tmpfs", "/tmp:rw,nosuid,nodev", "--env", "HOME=/tmp",
			"--workdir", build.workDir, "--entrypoint", "/half-pi-hand",
			"--mount", "type=bind,src=" + binaries.hand + ",dst=/half-pi-hand,readonly",
			"--mount", "type=bind,src=" + configDir + ",dst=/hand-config",
			"--mount", "type=bind,src=" + caPath + ",dst=/gateway-ca.pem,readonly",
			"--mount", pilotDockerMount(build.workDir, true),
			"--mount", pilotDockerMount(build.taskDir, false),
			image, "--config", "/hand-config/hand.toml", "--ca-file", "/gateway-ca.pem",
		}
		process := startTestProcess(t, name, docker, build.workDir, hostHome, args...)
		awaitReady(t, process, func(value handReady) bool {
			return value.Type == "hand.ready" && value.HandID == build.credential.Label
		})
		t.Logf("pilot Hand %s is running in container %s", build.credential.Label, name)
		hands = append(hands, process)
	}
	return hands
}

func pilotDockerMount(path string, readOnly bool) string {
	path = filepath.Clean(path)
	mount := "type=bind,src=" + path + ",dst=" + path
	if readOnly {
		mount += ",readonly"
	}
	return mount
}
