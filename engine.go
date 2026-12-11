//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	jobObjectExtLimitInfo        = 9
	jobObjectLimitKillOnJobClose = 0x00002000
	processSetQuota              = 0x0100
)

type jobObjectBasicLimitInformation struct {
	perProcessUserTimeLimit int64
	perJobUserTimeLimit     int64
	limitFlags              uint32
	minimumWorkingSetSize   uintptr
	maximumWorkingSetSize   uintptr
	activeProcessLimit      uint32
	affinity                uintptr
	priorityClass           uint32
	schedulingClass         uint32
}

type jobObjectExtendedLimitInformation struct {
	basic                 jobObjectBasicLimitInformation
	ioRate                [6]uint64
	processMemoryLimit    uintptr
	jobMemoryLimit        uintptr
	peakProcessMemoryUsed uintptr
	peakJobMemoryUsed     uintptr
}

var (
	killJob     syscall.Handle
	killJobErr  error
	killJobOnce sync.Once
)

// ensureKillJob creates the job that ends every basalt process when this program ends, however
// it ends. basalt puts its own children in a job of its own, so ending this job ends the whole
// chain: basalt serve, the Python server and the engine.
func ensureKillJob() error {
	killJobOnce.Do(func() {
		kernel32 := syscall.NewLazyDLL("kernel32.dll")
		create := kernel32.NewProc("CreateJobObjectW")
		setInfo := kernel32.NewProc("SetInformationJobObject")

		job, _, err := create.Call(0, 0)
		if job == 0 {
			killJobErr = fmt.Errorf("CreateJobObjectW: %w", err)
			return
		}

		var limits jobObjectExtendedLimitInformation
		limits.basic.limitFlags = jobObjectLimitKillOnJobClose
		ok, _, setErr := setInfo.Call(
			job,
			uintptr(jobObjectExtLimitInfo),
			uintptr(unsafe.Pointer(&limits)),
			unsafe.Sizeof(limits),
		)
		if ok == 0 {
			syscall.CloseHandle(syscall.Handle(job))
			killJobErr = fmt.Errorf("SetInformationJobObject: %w", setErr)
			return
		}
		killJob = syscall.Handle(job)
	})
	return killJobErr
}

// assignToKillJob puts one running process into the kill job.
func assignToKillJob(pid int) error {
	if err := ensureKillJob(); err != nil {
		return err
	}
	handle, err := syscall.OpenProcess(processSetQuota, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess %d: %w", pid, err)
	}
	defer syscall.CloseHandle(handle)

	assign := syscall.NewLazyDLL("kernel32.dll").NewProc("AssignProcessToJobObject")
	ok, _, err := assign.Call(uintptr(killJob), uintptr(handle))
	if ok == 0 {
		return fmt.Errorf("AssignProcessToJobObject %d: %w", pid, err)
	}
	return nil
}

// closeKillJob releases the job, which ends every process still inside it.
func closeKillJob() {
	if killJob != 0 {
		syscall.CloseHandle(killJob)
		killJob = 0
	}
}

// engineProcess tracks the basalt child so Wait runs once per child and stop waits for it.
type engineProcess struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{}
}

var engine = &engineProcess{}

func (p *engineProcess) start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.stopLocked(); err != nil {
		return err
	}

	args := []string{
		"serve",
		"--config", paths.ServerCfg,
		"--python", paths.Python,
	}
	if apiKeyPath != "" {
		args = append(args, "--api-key-file", apiKeyPath)
	}
	cmd := exec.Command(paths.Engine, args...)
	cmd.Dir = paths.Root
	cmd.Stdout = &priorityWriter{primary: os.Stdout, secondary: serverLog}
	cmd.Stderr = &priorityWriter{primary: os.Stderr, secondary: serverLog}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", paths.Engine, err)
	}
	p.cmd = cmd
	p.done = make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(p.done)
	}()

	if err := assignToKillJob(cmd.Process.Pid); err != nil {
		log.Printf("[!] basalt is outside the kill job: %v", err)
	}
	return nil
}

// stopLocked ends the tracked child. Killing basalt serve ends the Python server and the engine
// with it, because basalt starts them inside a job that closes with its owner.
func (p *engineProcess) stopLocked() error {
	if p.cmd == nil || p.cmd.Process == nil {
		p.cmd = nil
		p.done = nil
		return nil
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		log.Printf("[-] kill basalt: %v", err)
	}
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		return errors.New("basalt did not exit within 5s")
	}
	p.cmd = nil
	p.done = nil
	return nil
}

func (p *engineProcess) stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopLocked()
}

// exited returns the channel closed when the tracked child ends. It is nil before the first
// start, and selecting on a nil channel blocks forever, which is what a caller wants there.
func (p *engineProcess) exited() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done
}

func (p *engineProcess) restart() error {
	if err := loadConfig(); err != nil {
		log.Printf("[!] config reload failed: %v", err)
	}
	if err := resolvePaths(); err != nil {
		return err
	}
	return p.start()
}

type healthBody struct {
	Status   string  `json:"status"`
	Loaded   bool    `json:"loaded"`
	Progress float64 `json:"progress"`
	Message  string  `json:"message"`
}

// waitForServer polls /health until the Python server answers. A 503 counts as up: with
// health-loading 503 the server answers that while a model loads. It ends early when the child
// exits first, so a start failure reports at once instead of after the timeout.
func waitForServer(timeout time.Duration, exited <-chan struct{}) error {
	deadline := time.After(timeout)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	client := &http.Client{Timeout: 3 * time.Second}
	url := serverOrigin() + "/health"

	for {
		select {
		case <-exited:
			return errors.New("basalt exited before it answered /health")
		case <-ticker.C:
			resp, err := client.Get(url)
			if err != nil {
				continue
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			resp.Body.Close()

			var health healthBody
			if json.Unmarshal(body, &health) != nil || health.Status == "" {
				continue
			}
			if health.Status == "loading" && health.Message != "" {
				log.Printf("[i] %s", health.Message)
			}
			if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusServiceUnavailable {
				return nil
			}
			log.Printf("[i] /health answered %d", resp.StatusCode)
		case <-deadline:
			return fmt.Errorf("timeout waiting for basalt on port %d", serverPort)
		}
	}
}
