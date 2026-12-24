package climount

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2
	ExitBusy  = 3
)

// StatusFile is written by the desktop manager and read by `devmount status`.
type StatusFile struct {
	State         string `json:"state"`
	Drive         string `json:"drive,omitempty"`
	Address       string `json:"address,omitempty"`
	Workspace     string `json:"workspace,omitempty"`
	LastError     string `json:"lastError,omitempty"`
	FailureReason string `json:"failureReason,omitempty"`
	FailureStage  string `json:"failureStage,omitempty"`
	WinFspReady   bool   `json:"winFspReady"`
	PID           int    `json:"pid,omitempty"`
}

type Options struct {
	StatusPath  string
	LogPath     string
	MountBinary string
	Stdout      io.Writer
	Stderr      io.Writer
	LookPath    func(string) (string, error)
	Run         func(*exec.Cmd) error
}

func DefaultStatusPath() string {
	root, err := os.UserConfigDir()
	if err != nil || root == "" {
		return filepath.Join(os.TempDir(), "DeveloperMount", "cli-status.json")
	}
	return filepath.Join(root, "DeveloperMount", "cli-status.json")
}

func WriteStatus(path string, status StatusFile) error {
	if path == "" {
		path = DefaultStatusPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(status, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}

func ReadStatus(path string) (StatusFile, error) {
	if path == "" {
		path = DefaultStatusPath()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return StatusFile{State: "idle"}, nil
		}
		return StatusFile{}, err
	}
	var status StatusFile
	if err := json.Unmarshal(data, &status); err != nil {
		return StatusFile{}, err
	}
	if status.State == "" {
		status.State = "idle"
	}
	return status, nil
}

func Run(args []string, opts Options) int {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: devmount status | mount | unmount | logs")
		return ExitUsage
	}
	switch args[0] {
	case "status":
		return runStatus(stdout, stderr, opts)
	case "mount":
		return runMount(args[1:], stdout, stderr, opts)
	case "unmount":
		return runUnmount(stdout, stderr, opts)
	case "logs":
		return runLogs(stdout, stderr, opts)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", args[0])
		return ExitUsage
	}
}

func runStatus(stdout, stderr io.Writer, opts Options) int {
	status, err := ReadStatus(opts.StatusPath)
	if err != nil {
		fmt.Fprintf(stderr, "status: %v\n", err)
		return ExitError
	}
	fmt.Fprintf(stdout, "state=%s", status.State)
	if status.Drive != "" {
		fmt.Fprintf(stdout, " drive=%s:", status.Drive)
	}
	if status.Address != "" {
		fmt.Fprintf(stdout, " address=%s", status.Address)
	}
	if status.FailureReason != "" {
		fmt.Fprintf(stdout, " reason=%s", status.FailureReason)
	}
	if status.LastError != "" {
		fmt.Fprintf(stdout, " error=%s", status.LastError)
	}
	fmt.Fprintln(stdout)
	if status.State == "error" {
		return ExitError
	}
	return ExitOK
}

func runMount(args []string, stdout, stderr io.Writer, opts Options) int {
	status, _ := ReadStatus(opts.StatusPath)
	if status.State == "mounted" || status.State == "connecting" {
		fmt.Fprintln(stderr, "already mounted")
		return ExitBusy
	}
	binary := opts.MountBinary
	if binary == "" {
		look := opts.LookPath
		if look == nil {
			look = exec.LookPath
		}
		path, err := look("devmount-winfsp")
		if err != nil {
			fmt.Fprintln(stderr, "mount_missing: devmount-winfsp not found")
			return ExitError
		}
		binary = path
	}
	cmd := exec.Command(binary, append([]string{"-op", "mount"}, args...)...)
	run := opts.Run
	if run == nil {
		run = func(c *exec.Cmd) error { return c.Start() }
	}
	if err := run(cmd); err != nil {
		fmt.Fprintf(stderr, "mount_start_failed: %v\n", err)
		_ = WriteStatus(opts.StatusPath, StatusFile{State: "error", LastError: err.Error(), FailureReason: "mount_start_failed", FailureStage: "mount"})
		return ExitError
	}
	fmt.Fprintln(stdout, "state=connecting")
	return ExitOK
}

func runUnmount(stdout, stderr io.Writer, opts Options) int {
	status, err := ReadStatus(opts.StatusPath)
	if err != nil {
		fmt.Fprintf(stderr, "unmount: %v\n", err)
		return ExitError
	}
	if status.State == "idle" || status.State == "unmounted" {
		fmt.Fprintln(stdout, "state=unmounted")
		return ExitOK
	}
	if status.PID > 0 {
		proc, err := os.FindProcess(status.PID)
		if err == nil {
			_ = proc.Kill()
		}
	}
	next := StatusFile{State: "unmounted", WinFspReady: status.WinFspReady}
	if err := WriteStatus(opts.StatusPath, next); err != nil {
		fmt.Fprintf(stderr, "unmount: %v\n", err)
		return ExitError
	}
	fmt.Fprintln(stdout, "state=unmounted")
	return ExitOK
}

func runLogs(stdout, stderr io.Writer, opts Options) int {
	path := opts.LogPath
	if path == "" {
		fmt.Fprintln(stderr, "logs path is empty")
		return ExitError
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintln(stdout, "(no logs)")
			return ExitOK
		}
		fmt.Fprintf(stderr, "logs: %v\n", err)
		return ExitError
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		fmt.Fprintln(stdout, "(no logs)")
		return ExitOK
	}
	fmt.Fprintln(stdout, text)
	return ExitOK
}
