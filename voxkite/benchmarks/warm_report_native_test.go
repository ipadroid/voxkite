//go:build native

package benchmarks

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/providers/sherpa"
)

func warmReportSupported() bool { return runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" }

func machineValue(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "", fmt.Errorf("%s failed or timed out", name)
	}
	value := strings.TrimSpace(string(out))
	if value == "" {
		return "", fmt.Errorf("%s returned empty output", name)
	}
	return value, nil
}

func warmReport(samples []benchmarkSample, duration time.Duration, threads int) (string, error) {
	cpu, err := machineValue("sysctl", "-n", "machdep.cpu.brand_string")
	if err != nil {
		return "", err
	}
	mem, err := machineValue("sysctl", "-n", "hw.memsize")
	if err != nil {
		return "", err
	}
	ram, err := strconv.ParseInt(mem, 10, 64)
	if err != nil || ram <= 0 {
		return "", errors.New("invalid hw.memsize")
	}
	osVersion, err := machineValue("sw_vers", "-productVersion")
	if err != nil {
		return "", err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", errors.New("cannot generate run ID")
	}
	run := benchmarkRun{
		runID:       hex.EncodeToString(id[:]),
		platform:    runtime.GOOS + "/" + runtime.GOARCH,
		cpu:         cpu,
		ramBytes:    ram,
		os:          osVersion,
		goVersion:   runtime.Version(),
		modelID:     sherpa.SenseVoiceModelID,
		modelSHA256: senseVoiceModelSHA256,
		threads:     threads,
		audioMS:     float64(duration) / float64(time.Millisecond),
		samples:     samples,
	}
	var out bytes.Buffer
	if err := writeBenchmarkRun(&out, run); err != nil {
		return "", err
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}
