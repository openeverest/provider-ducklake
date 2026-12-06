package provider

const (
	connectionContractVersion = "v1"
	connectionType            = "ducklake"
)

var requiredConnectionContractKeys = []string{
	"contractVersion",
	"targetType",
	"capabilities",
	"revision",
	"startupSQL",
	"attachSpec",
	"catalogHost",
	"catalogPort",
	"catalogDatabase",
	"catalogUsername",
	"catalogPassword",
	"metadataSchema",
	"dataPath",
	"storageEndpoint",
	"storageBucket",
	"storagePrefix",
	"storageAccessKeyId",
	"storageSecretAccess",
	"storageUseSSL",
	"storagePathStyle",
	"duckdbVersion",
}

var optionalConnectionContractKeys = []string{
	"storageRegion",
	"initializationRevision",
	"catalogReachable",
	"storageReachable",
	"healthObservedAt",
	"storageBackend",
	"storageBasicOperations",
	"storagePrefixIsolation",
	"storageVersioning",
	"storageDeleteMarkers",
	"storageScopedCredentials",
	"storageCredentialClass",
	"storageCredentialSource",
	"storageRecovery",
	"recoveryContractVersion",
	"recoveryMode",
	"recoveryState",
	"recoveryReason",
	"recoveryMessage",
	"recoveryCatalogStorage",
	"recoveryEarliestTime",
	"recoveryLatestTime",
	"recoveryObjectRetention",
}
