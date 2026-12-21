package provider

import (
	"fmt"

	s3class "github.com/openeverest/openeverest/v2/backupstorageclasses/s3"
	"github.com/openeverest/provider-ducklake/definition"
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
	backendLinode    = "linode"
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
	backendLinode: {
		Name:              backendLinode,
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
	minIOCertifiedRelease = "RELEASE.2025-04-22T22-12-26Z"
	linodeCertifiedRegion = "us-ord"
)

var certifiedMinIOCapabilities = storageCapabilities{
	Name:              backendMinIO,
	BasicOperations:   capabilityVerified,
	TLSPathStyle:      capabilityVerified,
	PrefixIsolation:   capabilityVerified,
	ConcurrentIO:      capabilityVerified,
	ScopedCredentials: capabilityVerified,
	Versioning:        capabilityUnknown,
	DeleteMarkers:     capabilityUnknown,
	LifecycleRules:    capabilityUnknown,
	Recovery:          capabilityUnknown,
}

var certifiedLinodeCapabilities = storageCapabilities{
	Name:              backendLinode,
	BasicOperations:   capabilityVerified,
	TLSPathStyle:      capabilityVerified,
	PrefixIsolation:   capabilityUnknown,
	ConcurrentIO:      capabilityVerified,
	Versioning:        capabilityUnknown,
	DeleteMarkers:     capabilityUnknown,
	ScopedCredentials: capabilityUnknown,
	LifecycleRules:    capabilityUnknown,
	Recovery:          capabilityVerified,
	// Prefix isolation, versioning, delete markers, scoped credentials and
	// lifecycle rules were not covered by the bucket-limited cloud drill.
}

func resolveStorageBackend(
	explicit, version string,
	parameters s3class.Parameters,
	attestations *definition.StorageBackendAttestations,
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
	if implementation == backendOther &&
		backend != backendLinode &&
		backend != backendSeaweedFS &&
		backend != backendOther {
		return storageCapabilities{}, fmt.Errorf(
			"backend %q conflicts with generic BackupStorage implementation %q", backend, implementation)
	}
	if backend != backendMinIO && backend != backendLinode && version != "" {
		return storageCapabilities{},
			fmt.Errorf("backendVersion is only valid for backends %q and %q",
				backendMinIO, backendLinode)
	}
	if backend == backendMinIO && version != "" {
		if version == minIOCertifiedRelease {
			capabilities = certifiedMinIOCapabilities
		}
	}
	if backend == backendLinode && version != "" {
		if version == linodeCertifiedRegion {
			capabilities = certifiedLinodeCapabilities
		}
	}
	if attestations != nil {
		if backend != backendMinIO || version != minIOCertifiedRelease {
			return storageCapabilities{},
				fmt.Errorf("backend attestations require certified MinIO release %q",
					minIOCertifiedRelease)
		}
		if attestations.Versioning {
			capabilities.Versioning = capabilityVerified
		}
		if attestations.DeleteMarkers {
			capabilities.DeleteMarkers = capabilityVerified
		}
		if attestations.Recovery {
			capabilities.Recovery = capabilityVerified
		}
		if attestations.LifecycleRulesSafe {
			capabilities.LifecycleRules = capabilityVerified
		}
	}
	return capabilities, nil
}
