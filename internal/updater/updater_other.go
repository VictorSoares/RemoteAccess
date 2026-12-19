//go:build !windows

package updater

func applySelfReplace(currentExe, newExe string, onBeforeExit func()) error {
	return nil
}
