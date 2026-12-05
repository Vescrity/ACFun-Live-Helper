package main

import "os/exec"

type sysStatsState struct{}

func newSysStatsState() *sysStatsState {
	return &sysStatsState{}
}

func (*sysStatsState) collect() (cpu, mem float64) {
	return 0, 0
}

func getPlatformFonts() []string {
	return []string{"Arial", "Helvetica", "PingFang SC", "sans-serif"}
}

func windowsHideWindow(_ *exec.Cmd) {}
