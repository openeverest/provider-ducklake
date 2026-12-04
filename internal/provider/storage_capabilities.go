package provider

import (
	"fmt"

	s3class "github.com/openeverest/openeverest/v2/backupstorageclasses/s3"
)

type capability string

const (
	capabilityUnknown     capability = "unknown"
	capabilityVerified    capability = "verified"
	capabilityUnsupported capability = "unsupported"
)

func (c capability) String() string {
	return string(c)
}

type storageCapabilities struct {
	Name              string
	BasicOperations   capability
	PrefixIsolation   capability
	Versioning        capability
	DeleteMarkers     capability
	ScopedCredentials capability
	Recovery          capability
}

const (
	backendAWS       = "aws"
	backendMinIO     = "minio"
	backendCeph      = "ceph"
	backendGCS       = "gcs"
	backendSeaweedFS = "seaweedfs"
	backendOther     = "other"
)

var storageSupportMatrix = map[string]storageCapabilities{
	backendAWS: {
		Name:              backendAWS,
		BasicOperations:   capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
	backendMinIO: {
		Name:              backendMinIO,
		BasicOperations:   capabilityVerified,
		PrefixIsolation:   capabilityVerified,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityVerified,
		Recovery:          capabilityUnknown,
	},
	backendCeph: {
		Name:              backendCeph,
		BasicOperations:   capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
	backendGCS: {
		Name:              backendGCS,
		BasicOperations:   capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
	backendSeaweedFS: {
		Name:              backendSeaweedFS,
		BasicOperations:   capabilityVerified,
		PrefixIsolation:   capabilityVerified,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
	backendOther: {
		Name:              backendOther,
		BasicOperations:   capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
}

func resolveStorageBackend(explicit string, parameters s3class.Parameters) (storageCapabilities, error) {
	implementation := string(parameters.EffectiveImplementation())
	backend := implementation
	if explicit != "" {
		backend = explicit
	}
	capabilities, ok := storageSupportMatrix[backend]
	if !ok {
		return storageCapabilities{}, fmt.Errorf("unknown backend %q", backend)
	}
	if implementation != backendOther && backend != implementation {
		return storageCapabilities{}, fmt.Errorf(
			"backend %q conflicts with BackupStorage implementation %q", backend, implementation)
	}
	if implementation == backendOther && backend != backendSeaweedFS && backend != backendOther {
		return storageCapabilities{}, fmt.Errorf(
			"backend %q conflicts with generic BackupStorage implementation %q", backend, implementation)
	}
	return capabilities, nil
}
