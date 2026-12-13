package service

import (
	"testing"
)

func TestServiceConstants(t *testing.T) {
	if ServiceName != "RemoteAccessService" {
		t.Fatalf("Esperado ServiceName 'RemoteAccessService', obtido '%s'", ServiceName)
	}
	if ServiceDisplayName == "" {
		t.Fatal("ServiceDisplayName não deve ser vazio")
	}
	if ServiceDescription == "" {
		t.Fatal("ServiceDescription não deve ser vazio")
	}
}

func TestIsWindowsService(t *testing.T) {
	// Durante execução normal de testes unitários, o processo não deve ser detectado como serviço SCM
	isSvc := IsWindowsService()
	if isSvc {
		t.Errorf("Teste unitário não deve rodar como serviço Windows")
	}
}
