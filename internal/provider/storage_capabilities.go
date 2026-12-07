package provider

import (
	"fmt"
	"time"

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
	TLSPathStyle      capability
	PrefixIsolation   capability
	ConcurrentIO      capability
	Versioning        capability
	DeleteMarkers     capability
	ScopedCredentials capability
	LifecycleRules    capability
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
		TLSPathStyle:      capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		ConcurrentIO:      capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		LifecycleRules:    capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
	backendMinIO: {
		Name:              backendMinIO,
		BasicOperations:   capabilityUnknown,
		TLSPathStyle:      capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		ConcurrentIO:      capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		LifecycleRules:    capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
	backendCeph: {
		Name:              backendCeph,
		BasicOperations:   capabilityUnknown,
		TLSPathStyle:      capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		ConcurrentIO:      capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		LifecycleRules:    capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
	backendGCS: {
		Name:              backendGCS,
		BasicOperations:   capabilityUnknown,
		TLSPathStyle:      capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		ConcurrentIO:      capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		LifecycleRules:    capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
	backendSeaweedFS: {
		Name:              backendSeaweedFS,
		BasicOperations:   capabilityVerified,
		TLSPathStyle:      capabilityUnknown,
		PrefixIsolation:   capabilityVerified,
		ConcurrentIO:      capabilityVerified,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityVerified,
		LifecycleRules:    capabilityUnknown,
		Recovery:          capabilityVerified,
	},
	backendOther: {
		Name:              backendOther,
		BasicOperations:   capabilityUnknown,
		TLSPathStyle:      capabilityUnknown,
		PrefixIsolation:   capabilityUnknown,
		ConcurrentIO:      capabilityUnknown,
		Versioning:        capabilityUnknown,
		DeleteMarkers:     capabilityUnknown,
		ScopedCredentials: capabilityUnknown,
		LifecycleRules:    capabilityUnknown,
		Recovery:          capabilityUnknown,
	},
}

const (
	minIOMinimumVersion = "RELEASE.2025-04-22T22-12-26Z"
	minIOReleaseLayout  = "RELEASE.2006-01-02T15-04-05Z"
)

var certifiedMinIOCapabilities = storageCapabilities{
	Name:              backendMinIO,
	BasicOperations:   capabilityVerified,
	TLSPathStyle:      capabilityVerified,
	PrefixIsolation:   capabilityVerified,
	ConcurrentIO:      capabilityVerified,
	Versioning:        capabilityVerified,
	DeleteMarkers:     capabilityVerified,
	ScopedCredentials: capabilityVerified,
	LifecycleRules:    capabilityVerified,
	Recovery:          capabilityVerified,
}

func resolveStorageBackend(
	explicit, version string,
	parameters s3class.Parameters,
) (storageCapabilities, error) {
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
	if backend != backendMinIO && version != "" {
		return storageCapabilities{},
			fmt.Errorf("backendVersion is only valid for backend %q", backendMinIO)
	}
	if backend == backendMinIO && version != "" {
		release, err := time.Parse(minIOReleaseLayout, version)
		if err != nil {
			return storageCapabilities{}, fmt.Errorf(
				"invalid MinIO backendVersion %q: expected RELEASE.YYYY-MM-DDTHH-MM-SSZ",
				version)
		}
		minimum, err := time.Parse(minIOReleaseLayout, minIOMinimumVersion)
		if err != nil {
			panic(err)
		}
		if !release.Before(minimum) {
			return certifiedMinIOCapabilities, nil
		}
	}
	return capabilities, nil
}
