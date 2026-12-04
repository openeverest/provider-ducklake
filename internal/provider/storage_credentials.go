package provider

import "fmt"

type storageCredentialClass string

const (
	storageCredentialBootstrap   storageCredentialClass = "bootstrap"
	storageCredentialReadOnly    storageCredentialClass = "read-only"
	storageCredentialReadWrite   storageCredentialClass = "read-write"
	storageCredentialMaintenance storageCredentialClass = "maintenance"
)

func validStorageCredentialClass(class storageCredentialClass) bool {
	switch class {
	case storageCredentialBootstrap, storageCredentialReadOnly,
		storageCredentialReadWrite, storageCredentialMaintenance:
		return true
	default:
		return false
	}
}

func resolveStorageCredentialClass(explicit string, scoped capability) (storageCredentialClass, error) {
	class := storageCredentialClass(explicit)
	if class == "" {
		class = storageCredentialBootstrap
	}
	if !validStorageCredentialClass(class) {
		return "", fmt.Errorf("unsupported credential class %q", class)
	}
	if class != storageCredentialBootstrap && scoped != capabilityVerified {
		return "", fmt.Errorf(
			"credential class %q requires verified scoped credentials; backend capability is %q",
			class, scoped)
	}
	return class, nil
}
