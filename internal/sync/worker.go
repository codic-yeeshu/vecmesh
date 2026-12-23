package sync

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/codic-yeeshu/vecmesh/internal/config"
)

// LowerPriority applies OS nice throttling inside the detached sync worker (ADR-003).
func LowerPriority() {
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)
}

// SpawnBackgroundWorker launches a detached `vecmesh worker` process that exits cleanly when done (0 MB idle RAM).
func SpawnBackgroundWorker(exePath, home, wsName, repoFilter string, noFetch, full bool) (int, string, error) {
	logPath := config.WorkerLogPath(home, wsName)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return 0, "", fmt.Errorf("create worker log dir: %w", err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, "", fmt.Errorf("open worker log: %w", err)
	}
	defer logFile.Close()

	args := []string{"worker", "--workspace", wsName}
	if repoFilter != "" {
		args = append(args, "--repo", repoFilter)
	}
	if noFetch {
		args = append(args, "--no-fetch")
	}
	if full {
		args = append(args, "--full")
	}

	cmd := exec.Command(exePath, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, "", fmt.Errorf("spawn background worker: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, logPath, nil
}
