package provider

import (
	"fmt"

	s3class "github.com/openeverest/openeverest/v2/backupstorageclasses/s3"
)

type storageCredentialClass string

const (
	storageCredentialBootstrap   storageCredentialClass = "bootstrap"
	storageCredentialReadOnly    storageCredentialClass = "read-only"
	storageCredentialReadWrite   storageCredentialClass = "read-write"
	storageCredentialMaintenance storageCredentialClass = "maintenance"
)

const (
	storageCredentialAccessKey = s3class.KeyAWSAccessKeyID
	storageCredentialSecretKey = s3class.KeyAWSSecretAccessKey
)

type storageCredentialSource string

const (
	storageCredentialSourceBackupStorage    storageCredentialSource = "backup-storage"
	storageCredentialSourceReferencedSecret storageCredentialSource = "referenced-secret"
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

func resolveStorageCredentialClass(
	explicit, secretRef string,
	backend storageCapabilities,
) (storageCredentialClass, error) {
	class := storageCredentialClass(explicit)
	if class == "" {
		class = storageCredentialBootstrap
	}
	if !validStorageCredentialClass(class) {
		return "", fmt.Errorf("unsupported credential class %q", class)
	}
	if class == storageCredentialBootstrap && secretRef != "" {
		return "", fmt.Errorf(
			"credentialSecretRef is only valid for a non-bootstrap credential class")
	}
	if class != storageCredentialBootstrap && secretRef == "" {
		return "", fmt.Errorf(
			"credential class %q requires credentialSecretRef", class)
	}
	if class != storageCredentialBootstrap && backend.ScopedCredentials != capabilityVerified {
		return "", fmt.Errorf(
			"backend %q does not have verified scoped credential support", backend.Name)
	}
	return class, nil
}

func storageCredentialCapabilities(class storageCredentialClass) string {
	if class == storageCredentialReadOnly {
		return "read"
	}
	return "read,write"
}
