package llm

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ServerSpec holds the frozen startup parameters of llama-server.
//
// The three models differ in the model file and in the alias only. Every other
// argument is identical, so the comparison measures the model and nothing else.
type ServerSpec struct {
	BinaryPath   string
	ModelPath    string
	Alias        string
	Threads      int
	Port         int
	ContextSize  int
	Parallel     int
	GPULayers    int
	ReasoningOff bool
}

// Args returns the command line of the server.
func (s ServerSpec) Args() []string {
	args := []string{
		"-m", s.ModelPath,
		"--alias", s.Alias,
		"-c", strconv.Itoa(s.ContextSize),
		"-t", strconv.Itoa(s.Threads),
		"-np", strconv.Itoa(s.Parallel),
		"-ngl", strconv.Itoa(s.GPULayers),
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(s.Port),
	}
	if s.ReasoningOff {
		args = append(args, "--reasoning", "off")
	}
	return args
}

// SampleRSS returns the resident memory of a process in kilobytes.
func SampleRSS(pid int) (int64, error) {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, fmt.Errorf("sample the rss of pid %d: %w", pid, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return 0, fmt.Errorf("ps reported no rss for pid %d", pid)
	}
	value, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse the rss %q of pid %d: %w", fields[0], pid, err)
	}
	return value, nil
}

// RSSMonitor samples the resident memory of a process and keeps the peak.
type RSSMonitor struct {
	pid      int
	interval time.Duration

	mu      sync.Mutex
	maximum int64

	stopOnce sync.Once
	stop     chan struct{}
	done     chan struct{}
}

// NewRSSMonitor returns a monitor for the process.
func NewRSSMonitor(pid int, interval time.Duration) *RSSMonitor {
	return &RSSMonitor{
		pid:      pid,
		interval: interval,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start begins the sampling.
func (m *RSSMonitor) Start() {
	go func() {
		defer close(m.done)
		ticker := time.NewTicker(m.interval)
		defer ticker.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-ticker.C:
				value, err := SampleRSS(m.pid)
				if err != nil {
					continue
				}
				m.mu.Lock()
				if value > m.maximum {
					m.maximum = value
				}
				m.mu.Unlock()
			}
		}
	}()
}

// Stop ends the sampling and returns the peak in kilobytes.
func (m *RSSMonitor) Stop() int64 {
	m.stopOnce.Do(func() {
		close(m.stop)
		<-m.done
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.maximum
}

// Server is a managed llama-server process.
type Server struct {
	Spec          ServerSpec
	BaseURL       string
	ColdStart     time.Duration
	Props         Props
	PeakRSSKB     int64
	LogPath       string
	VersionOutput string

	cmd      *exec.Cmd
	monitor  *RSSMonitor
	logFile  *os.File
	stopOnce sync.Once
}

// HealthTimeout bounds the wait for the health endpoint of a fresh server.
const HealthTimeout = 180 * time.Second

// StartServer starts llama-server and waits until it reports healthy.
//
// The cold start is the time between the start of the process and the first
// successful health check.
func StartServer(ctx context.Context, spec ServerSpec, logPath string) (*Server, error) {
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, fmt.Errorf("create the server log %q: %w", logPath, err)
	}
	cmd := exec.Command(spec.BinaryPath, spec.Args()...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	server := &Server{
		Spec:    spec,
		BaseURL: fmt.Sprintf("http://127.0.0.1:%d", spec.Port),
		LogPath: logPath,
		cmd:     cmd,
		logFile: logFile,
	}
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return nil, fmt.Errorf("start llama-server: %w", err)
	}
	server.monitor = NewRSSMonitor(cmd.Process.Pid, 100*time.Millisecond)
	server.monitor.Start()

	client := NewClient(server.BaseURL, 10*time.Second)
	start := time.Now()
	deadline := start.Add(HealthTimeout)
	for {
		if _, err := client.Health(ctx); err == nil {
			server.ColdStart = time.Since(start)
			break
		}
		if time.Now().After(deadline) {
			server.Stop()
			return nil, fmt.Errorf("llama-server on port %d did not become healthy within %s", spec.Port, HealthTimeout)
		}
		select {
		case <-ctx.Done():
			server.Stop()
			return nil, fmt.Errorf("wait for llama-server: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}

	props, err := client.Props(ctx)
	if err != nil {
		server.Stop()
		return nil, fmt.Errorf("read the properties of llama-server: %w", err)
	}
	server.Props = props
	return server, nil
}

// Stop terminates the managed process. It only stops a process this package
// started.
func (s *Server) Stop() error {
	var err error
	s.stopOnce.Do(func() {
		if s.monitor != nil {
			s.PeakRSSKB = s.monitor.Stop()
		}
		if s.cmd != nil && s.cmd.Process != nil {
			if err := s.cmd.Process.Signal(syscall.SIGTERM); err != nil {
				_ = s.cmd.Process.Kill()
			}
			done := make(chan struct{})
			go func() {
				_ = s.cmd.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(15 * time.Second):
				_ = s.cmd.Process.Kill()
				<-done
			}
		}
		if s.logFile != nil {
			err = s.logFile.Close()
		}
	})
	return err
}
