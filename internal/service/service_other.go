//go:build !windows

package service

import (
	"errors"
)

const (
	ServiceName        = "RemoteAccessService"
	ServiceDisplayName = "RemoteAccess Remote Desktop Service"
	ServiceDescription = "Serviço do RemoteAccess (plataforma não suportada)"
)

func IsWindowsService() bool {
	return false
}

func RunService() error {
	return errors.New("serviço do Windows não suportado nesta plataforma")
}

func InstallService(exePath string) error {
	return errors.New("serviço do Windows não suportado nesta plataforma")
}

func UninstallService() error {
	return errors.New("serviço do Windows não suportado nesta plataforma")
}

func StartService() error {
	return errors.New("serviço do Windows não suportado nesta plataforma")
}

func StopService() error {
	return errors.New("serviço do Windows não suportado nesta plataforma")
}

func QueryStatus() (string, error) {
	return "Unsupported", nil
}

func EnsureRecovery() error {
	return errors.New("serviço do Windows não suportado nesta plataforma")
}

func TriggerSessionCheck() {}
