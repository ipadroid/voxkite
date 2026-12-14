//go:build !darwin && !linux

package llmruntime

import "os/exec"

func configureManagedCommand(_ *exec.Cmd) {}
func (p *execProcess) waitManaged() error { return p.cmd.Wait() }
func (p *execProcess) stopManaged() error { return terminate(p.cmd, p.done) }
