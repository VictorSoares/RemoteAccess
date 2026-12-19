//go:build windows

package updater

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}

func buildRestartArgs(existing []string) []string {
	hasNoBrowser := false
	args := make([]string, 0, len(existing)+1)
	for _, a := range existing {
		if a == "--no-browser" || a == "-no-browser" {
			hasNoBrowser = true
		}
		args = append(args, a)
	}
	if !hasNoBrowser {
		args = append(args, "--no-browser")
	}
	return args
}

func applySelfReplace(currentExe, newExe string, onBeforeExit func()) error {
	oldExe := currentExe + ".old"
	_ = os.Remove(oldExe)

	// Windows allows renaming a running .exe even though overwriting it is blocked.
	if err := os.Rename(currentExe, oldExe); err != nil {
		return fmt.Errorf("falha ao renomear executavel atual (verifique permissoes/Admin): %w", err)
	}

	if err := os.Rename(newExe, currentExe); err != nil {
		// Cross-volume move fallback (e.g. %TEMP% on another drive)
		if copyErr := copyFile(newExe, currentExe); copyErr != nil {
			_ = os.Rename(oldExe, currentExe)
			return fmt.Errorf("falha ao instalar novo executavel: %w", copyErr)
		}
		_ = os.Remove(newExe)
	}

	if onBeforeExit != nil {
		onBeforeExit()
	}

	args := buildRestartArgs(os.Args[1:])
	cmd := exec.Command(currentExe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000 | 0x00000008, // CREATE_NO_WINDOW | DETACHED_PROCESS
	}
	if err := cmd.Start(); err != nil {
		// Do not exit if relaunch fails; keep running and let user inspect logs
		return fmt.Errorf("falha ao reiniciar nova versao (%s): %w", strings.Join(args, " "), err)
	}

	os.Exit(0)
	return nil
}
