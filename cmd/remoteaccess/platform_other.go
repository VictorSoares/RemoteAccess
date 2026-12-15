//go:build !windows

package main

import (
	"fmt"
	"net/http"
	"os/exec"
	"runtime"
	"time"
)

func setWindowsAppUserModelID() {}

func syncProgramFilesExe() {}

func sweepExistingInstances(currentPID int, forceTakeover bool) {
	if !forceTakeover {
		return
	}
	client := &http.Client{Timeout: 300 * time.Millisecond}
	for port := 8080; port < 8090; port++ {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/app-terminate", port))
		if err == nil && resp != nil {
			_ = resp.Body.Close()
		}
	}
}

func acquireSingleInstanceLock(maxWait time.Duration) bool { return true }
func releaseSingleInstanceLock()                           {}
func acquireUserTrayLock() bool                            { return false }
func releaseUserTrayLock()                                 {}
func killActiveAppWindow()                                 {}

func runNativeAppWindow(url string) {
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", url).Start()
		return
	}
	_ = exec.Command("xdg-open", url).Start()
}
