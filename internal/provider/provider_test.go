package provider

import (
	"sort"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/backupstorageclasses"
	s3class "github.com/openeverest/openeverest/v2/backupstorageclasses/s3"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-ducklake/definition"
)

func TestValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		params string
		old    string
		want   int
	}{
		{
			name:   "valid generated catalog names",
			params: `{"catalog":{"instanceRef":"postgres"},"storage":{"name":"lake"}}`,
		},
		{
			name:   "missing storage",
			params: `{"catalog":{"instanceRef":"postgres"},"storage":{"name":""}}`,
			want:   1,
		},
		{
			name:   "ambiguous catalog",
			params: `{"catalog":{"instanceRef":"postgres","cluster":"catalog"},"storage":{"name":"lake"}}`,
			want:   1,
		},
		{
			name:   "unsafe prefix",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake"},"prefix":"../other"}`,
			want:   1,
		},
		{
			name:   "invalid postgres identifier",
			params: `{"catalog":{"cluster":"catalog","database":"Not-Safe"},"storage":{"name":"lake"}}`,
			want:   1,
		},
		{
			name:   "immutable storage",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"new"}}`,
			old:    `{"catalog":{"cluster":"catalog"},"storage":{"name":"old"}}`,
			want:   1,
		},
		{
			name:   "immutable storage backend",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","backend":"minio"}}`,
			old:    `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","backend":"aws"}}`,
			want:   1,
		},
		{
			name:   "immutable storage backend version",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","backend":"minio","backendVersion":"RELEASE.2025-04-22T22-12-26Z"}}`,
			old:    `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","backend":"minio"}}`,
			want:   1,
		},
		{
			name:   "immutable storage attestations",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","backend":"minio","backendVersion":"RELEASE.2025-04-22T22-12-26Z","attestations":{"recovery":true}}}`,
			old:    `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","backend":"minio","backendVersion":"RELEASE.2025-04-22T22-12-26Z"}}`,
			want:   1,
		},
		{
			name:   "unknown credential class",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","credentialClass":"owner"}}`,
			want:   1,
		},
		{
			name:   "scoped class requires secret",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","credentialClass":"read-only"}}`,
			want:   1,
		},
		{
			name:   "bootstrap cannot name secret",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","credentialSecretRef":"scoped"}}`,
			want:   1,
		},
		{
			name:   "immutable credential class",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","credentialClass":"read-write","credentialSecretRef":"scoped"}}`,
			old:    `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","credentialClass":"read-only","credentialSecretRef":"scoped"}}`,
			want:   1,
		},
		{
			name:   "immutable credential secret",
			params: `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","credentialClass":"read-only","credentialSecretRef":"new"}}`,
			old:    `{"catalog":{"cluster":"catalog"},"storage":{"name":"lake","credentialClass":"read-only","credentialSecretRef":"old"}}`,
			want:   1,
		},
	}

	p := &Provider{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := instanceWithParameters(tt.params)
			input := controller.ValidationInput{Instance: in}
			if tt.old != "" {
				input.Old = instanceWithParameters(tt.old)
			}
			if got := len(p.Validate(input).Errors); got != tt.want {
				t.Fatalf("validation errors = %d, want %d: %v", got, tt.want, p.Validate(input).Errors)
			}
		})
	}
}

func TestPostgresNameFitsIdentifierLimit(t *testing.T) {
	t.Parallel()
	name := postgresName("ducklake", "a-very-long-lakehouse-name-that-needs-to-be-shortened-because-postgres-identifiers-are-limited")
	if len(name) > 63 {
		t.Fatalf("name length = %d, want <= 63: %q", len(name), name)
	}

	if !postgresIdentifier.MatchString(name) {
		t.Fatalf("name is not a PostgreSQL identifier: %q", name)
	}
}

func TestDuckDBEndpointOmitsSchemeDefaultPorts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		endpoint backupstorageclasses.Endpoint
		want     string
	}{
		{backupstorageclasses.Endpoint{Host: "s3.example.test", Port: 80}, "s3.example.test"},
		{backupstorageclasses.Endpoint{Host: "s3.example.test", Port: 443, Secure: true}, "s3.example.test"},
		{backupstorageclasses.Endpoint{Host: "s3.example.test", Port: 8333}, "s3.example.test:8333"},
		{backupstorageclasses.Endpoint{Host: "2001:db8::1", Port: 8333}, "[2001:db8::1]:8333"},
	}
	for _, tt := range tests {
		if got := duckdbEndpoint(tt.endpoint); got != tt.want {
			t.Fatalf("duckdbEndpoint(%+v) = %q, want %q", tt.endpoint, got, tt.want)
		}
	}
}

func TestEnsureCatalogResourcesGrantsOnlyRolePassword(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme,
		rbacv1.AddToScheme,
		corev1alpha1.AddToScheme,
		cnpgv1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}

	cluster := &cnpgv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "catalog", Namespace: "team-a"},
		Spec: cnpgv1.ClusterSpec{
			ServiceAccountName: "catalog-runner",
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster).Build()
	instance := &corev1alpha1.Instance{
		TypeMeta: metav1.TypeMeta{
			APIVersion: corev1alpha1.GroupVersion.String(),
			Kind:       "Instance",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      "analytics",
			Namespace: "team-a",
			UID:       "lake-instance",
		},
	}
	ctx := controller.NewContext(t.Context(), cl, instance, "ducklake")
	desired := &desiredLake{
		cluster:  "catalog",
		database: "ducklake_analytics",
		role:     "ducklake_role_analytics",
	}

	if err := ensureCatalogResources(ctx, desired); err != nil {
		t.Fatal(err)
	}

	name := catalogSecretAccessName(instance.Name)
	access := &rbacv1.Role{}
	if err := cl.Get(t.Context(), client.ObjectKey{
		Namespace: instance.Namespace,
		Name:      name,
	}, access); err != nil {
		t.Fatal(err)
	}
	if len(access.Rules) != 1 ||
		len(access.Rules[0].ResourceNames) != 1 ||
		access.Rules[0].ResourceNames[0] != rolePasswordSecretName(instance.Name) {
		t.Fatalf("unexpected catalog Secret access: %+v", access.Rules)
	}

	binding := &rbacv1.RoleBinding{}
	if err := cl.Get(t.Context(), client.ObjectKey{
		Namespace: instance.Namespace,
		Name:      name,
	}, binding); err != nil {
		t.Fatal(err)
	}
	if len(binding.Subjects) != 1 ||
		binding.Subjects[0].Name != cluster.GetServiceAccountName() {
		t.Fatalf("unexpected catalog role binding: %+v", binding.Subjects)
	}
}

func TestProviderRegistersCatalogAccessRBACScheme(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	for _, add := range New().SchemeFuncs {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := scheme.ObjectKinds(&rbacv1.Role{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := scheme.ObjectKinds(&rbacv1.RoleBinding{}); err != nil {
		t.Fatal(err)
	}
}

func TestConnectionDetailsMatchesPluginEnvelope(t *testing.T) {
	t.Parallel()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      runtimeSecretName("analytics"),
			Namespace: "team-a",
		},
		Data: map[string][]byte{
			"contractVersion":     []byte(connectionContractVersion),
			"targetType":          []byte("ducklake"),
			"capabilities":        []byte("read,write"),
			"revision":            []byte("contract-revision"),
			"startupSQL":          []byte("LOAD ducklake;"),
			"attachSpec":          []byte("ATTACH 'ducklake:postgres:' AS lake"),
			"catalogHost":         []byte("catalog-rw.team-a.svc"),
			"catalogPort":         []byte("5432"),
			"catalogDatabase":     []byte("ducklake_analytics"),
			"catalogUsername":     []byte("ducklake_analytics"),
			"catalogPassword":     []byte("password"),
			"metadataSchema":      []byte("ducklake_analytics"),
			"dataPath":            []byte("s3://lakehouse/analytics/"),
			"storageEndpoint":     []byte("s3.example.test"),
			"storageRegion":       []byte("us-east-1"),
			"storageBucket":       []byte("lakehouse"),
			"storagePrefix":       []byte("analytics"),
			"storageAccessKeyId":  []byte("access"),
			"storageSecretAccess": []byte("secret"),
			"storageUseSSL":       []byte("true"),
			"storagePathStyle":    []byte("true"),
			"duckdbVersion":       []byte("1.5.6"),
			"internalOnly":        []byte("do-not-publish"),
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
	ctx := controller.NewContext(t.Context(), cl, &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "analytics", Namespace: "team-a"},
	}, "ducklake")

	details, err := connectionDetails(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if details.Type != "ducklake" || details.Password != "password" {
		t.Fatalf("unexpected connection details: %+v", details)
	}
	if details.AdditionalProperties["dataPath"] != "s3://lakehouse/analytics/" {
		t.Fatalf("dataPath = %q", details.AdditionalProperties["dataPath"])
	}
	if details.AdditionalProperties["contractVersion"] != connectionContractVersion {
		t.Fatalf("contractVersion = %q", details.AdditionalProperties["contractVersion"])
	}
	for key, want := range map[string]string{
		"targetType":    connectionType,
		"capabilities":  "read,write",
		"revision":      "contract-revision",
		"startupSQL":    "LOAD ducklake;",
		"duckdbVersion": "1.5.6",
	} {
		if got := details.AdditionalProperties[key]; got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
	if _, exists := details.AdditionalProperties["internalOnly"]; exists {
		t.Fatal("internal runtime Secret key leaked into the connection contract")
	}
}

func TestConnectionDetailsRejectsIncompleteContract(t *testing.T) {
	t.Parallel()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      runtimeSecretName("analytics"),
			Namespace: "team-a",
		},
		Data: map[string][]byte{"contractVersion": []byte(connectionContractVersion)},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
	ctx := controller.NewContext(t.Context(), cl, &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "analytics", Namespace: "team-a"},
	}, "ducklake")

	_, err := connectionDetails(ctx)
	if err == nil {
		t.Fatal("expected incomplete contract to fail")
	}
}

func TestSQLStringLiteralEscapesAttachPaths(t *testing.T) {
	t.Parallel()

	got := sqlStringLiteral("s3://bucket/team's-lake/")
	want := "'s3://bucket/team''s-lake/'"
	if got != want {
		t.Fatalf("sqlStringLiteral() = %q, want %q", got, want)
	}
}

func TestResolveStorageBackend(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		explicit string
		version  string
		impl     s3class.Implementation
		want     string
		wantErr  bool
	}{
		{name: "derive aws", impl: s3class.ImplementationAWS, want: backendAWS},
		{name: "derive minio without version", impl: s3class.ImplementationMinIO, want: backendMinIO},
		{name: "derive certified minio", impl: s3class.ImplementationMinIO, version: minIOCertifiedRelease, want: backendMinIO},
		{name: "future minio release remains unknown", impl: s3class.ImplementationMinIO, version: "RELEASE.2099-01-01T00-00-00Z", want: backendMinIO},
		{name: "version on aws", impl: s3class.ImplementationAWS, version: minIOCertifiedRelease, wantErr: true},
		{name: "identify linode generic endpoint", explicit: backendLinode, impl: s3class.ImplementationOther, want: backendLinode},
		{name: "identify certified linode region", explicit: backendLinode, version: linodeCertifiedRegion, impl: s3class.ImplementationOther, want: backendLinode},
		{name: "future linode region remains unknown", explicit: backendLinode, version: "future-region", impl: s3class.ImplementationOther, want: backendLinode},
		{name: "identify seaweedfs generic endpoint", explicit: backendSeaweedFS, impl: s3class.ImplementationOther, want: backendSeaweedFS},
		{name: "conflicting implementation", explicit: backendMinIO, impl: s3class.ImplementationAWS, wantErr: true},
		{name: "unknown override", explicit: "custom", impl: s3class.ImplementationOther, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := resolveStorageBackend(
				tt.explicit, tt.version, s3class.Parameters{Implementation: tt.impl}, nil)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected backend resolution to fail")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Name != tt.want {
				t.Fatalf("backend = %q, want %q", got.Name, tt.want)
			}
		})
	}
}

func TestLinodeStorageCapabilitiesAreEvidenceBound(t *testing.T) {
	t.Parallel()

	got, err := resolveStorageBackend(
		backendLinode,
		linodeCertifiedRegion,
		s3class.Parameters{Implementation: s3class.ImplementationOther},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	uncertified, err := resolveStorageBackend(
		backendLinode,
		"future-region",
		s3class.Parameters{Implementation: s3class.ImplementationOther},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if uncertified.BasicOperations != capabilityUnknown ||
		uncertified.Recovery != capabilityUnknown {
		t.Fatalf("uncertified Linode region inherited capabilities: %#v", uncertified)
	}
	for _, capability := range []struct {
		name string
		got  capability
		want capability
	}{
		{name: "basic operations", got: got.BasicOperations, want: capabilityVerified},
		{name: "TLS path style", got: got.TLSPathStyle, want: capabilityVerified},
		{name: "concurrent I/O", got: got.ConcurrentIO, want: capabilityVerified},
		{name: "recovery", got: got.Recovery, want: capabilityVerified},
		{name: "prefix isolation", got: got.PrefixIsolation, want: capabilityUnknown},
		{name: "scoped credentials", got: got.ScopedCredentials, want: capabilityUnknown},
	} {
		if capability.got != capability.want {
			t.Errorf("%s = %q, want %q", capability.name, capability.got, capability.want)
		}
	}
}

func TestResolveStorageCredentialClass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		explicit  string
		secretRef string
		want      storageCredentialClass
		wantErr   bool
	}{
		{name: "default is explicit bootstrap", want: storageCredentialBootstrap},
		{
			name:     "read-only requires referenced secret",
			explicit: string(storageCredentialReadOnly),
			wantErr:  true,
		},
		{
			name:      "referenced scoped read-only",
			explicit:  string(storageCredentialReadOnly),
			secretRef: "lake-readonly",
			want:      storageCredentialReadOnly,
		},
		{
			name:      "unknown class",
			explicit:  "owner",
			secretRef: "lake-owner",
			wantErr:   true,
		},
		{
			name:      "bootstrap rejects secret",
			secretRef: "source",
			wantErr:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			backend := storageSupportMatrix[backendSeaweedFS]
			got, err := resolveStorageCredentialClass(tt.explicit, tt.secretRef, backend)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected credential class resolution to fail")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("credential class = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveStorageCredentialClassRejectsUnverifiedBackend(t *testing.T) {
	t.Parallel()

	_, err := resolveStorageCredentialClass(
		string(storageCredentialReadOnly),
		"lake-readonly",
		storageSupportMatrix[backendOther],
	)
	if err == nil || !strings.Contains(err.Error(), "does not have verified scoped credential support") {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveStorageCredentialClassAcceptsCertifiedMinIO(t *testing.T) {
	t.Parallel()

	backend, err := resolveStorageBackend(
		"", minIOCertifiedRelease,
		s3class.Parameters{Implementation: s3class.ImplementationMinIO}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolveStorageCredentialClass(
		string(storageCredentialReadWrite), "lake-scoped", backend)
	if err != nil {
		t.Fatal(err)
	}
	if got != storageCredentialReadWrite {
		t.Fatalf("credential class = %q, want %q", got, storageCredentialReadWrite)
	}
}

func TestMinIOStorageCapabilitiesAreExplicitlyCertified(t *testing.T) {
	t.Parallel()

	minio, err := resolveStorageBackend(
		"", "RELEASE.2025-04-22T22-12-26Z",
		s3class.Parameters{Implementation: s3class.ImplementationMinIO},
		&definition.StorageBackendAttestations{
			Versioning: true, DeleteMarkers: true, Recovery: true,
			LifecycleRulesSafe: true,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]capability{
		"basic operations":   minio.BasicOperations,
		"TLS and path style": minio.TLSPathStyle,
		"prefix isolation":   minio.PrefixIsolation,
		"concurrent I/O":     minio.ConcurrentIO,
		"versioning":         minio.Versioning,
		"delete markers":     minio.DeleteMarkers,
		"scoped credentials": minio.ScopedCredentials,
		"lifecycle rules":    minio.LifecycleRules,
		"retained recovery":  minio.Recovery,
	} {
		if got != capabilityVerified {
			t.Errorf("%s = %q, want verified", name, got)
		}
	}

	aws := storageSupportMatrix[backendAWS]
	if aws.BasicOperations != capabilityUnknown || aws.Recovery != capabilityUnknown {
		t.Fatal("AWS capabilities must not be inferred from MinIO certification")
	}

	undeclared, err := resolveStorageBackend(
		"", "",
		s3class.Parameters{Implementation: s3class.ImplementationMinIO}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if undeclared.BasicOperations != capabilityUnknown ||
		undeclared.Recovery != capabilityUnknown {
		t.Fatal("MinIO capabilities must be unknown without a certified version declaration")
	}
	older, err := resolveStorageBackend(
		"", "RELEASE.2025-04-08T15-41-24Z",
		s3class.Parameters{Implementation: s3class.ImplementationMinIO}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if older.BasicOperations != capabilityUnknown {
		t.Fatal("an untested MinIO release must remain unknown")
	}
	future, err := resolveStorageBackend(
		"", "RELEASE.2099-01-01T00-00-00Z",
		s3class.Parameters{Implementation: s3class.ImplementationMinIO}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if future.BasicOperations != capabilityUnknown {
		t.Fatal("a future MinIO release must not inherit certification")
	}
	baseCapabilities, err := resolveStorageBackend(
		"", minIOCertifiedRelease,
		s3class.Parameters{Implementation: s3class.ImplementationMinIO}, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]capability{
		"versioning": baseCapabilities.Versioning, "delete markers": baseCapabilities.DeleteMarkers,
		"lifecycle rules": baseCapabilities.LifecycleRules, "recovery": baseCapabilities.Recovery,
	} {
		if got != capabilityUnknown {
			t.Errorf("%s = %q without operator attestation, want unknown", name, got)
		}
	}
	if _, err := resolveStorageBackend(
		"", "RELEASE.2099-01-01T00-00-00Z",
		s3class.Parameters{Implementation: s3class.ImplementationMinIO},
		&definition.StorageBackendAttestations{Recovery: true},
	); err == nil {
		t.Fatal("future release accepted operator attestation")
	}
}

func TestStorageCredentialCapabilities(t *testing.T) {
	t.Parallel()

	tests := []struct {
		class storageCredentialClass
		want  string
	}{
		{class: storageCredentialBootstrap, want: "read,write"},
		{class: storageCredentialReadOnly, want: "read"},
		{class: storageCredentialReadWrite, want: "read,write"},
		{class: storageCredentialMaintenance, want: "read,write"},
	}
	for _, tt := range tests {
		t.Run(string(tt.class), func(t *testing.T) {
			t.Parallel()
			if got := storageCredentialCapabilities(tt.class); got != tt.want {
				t.Fatalf("capabilities = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestConnectionRevisionChangesWithCredentialRevision(t *testing.T) {
	t.Parallel()

	desired := &desiredLake{
		image:              "duckdb/duckdb:1.5.6",
		ducklakeVersion:    "1.5.6",
		cluster:            "catalog",
		database:           "ducklake_test",
		role:               "ducklake_role_test",
		metadataSchema:     "ducklake_test",
		dataPath:           "s3://lakehouse/test/",
		storageSecretRef:   "lake-credentials",
		credentialRevision: "100",
	}
	base := connectionRevision(desired, "200")
	desired.credentialRevision = "101"
	storageRotated := connectionRevision(desired, "200")
	desired.credentialRevision = "100"
	catalogRotated := connectionRevision(desired, "201")

	if base == storageRotated {
		t.Fatal("storage credential rotation did not change contract revision")
	}
	if base == catalogRotated {
		t.Fatal("catalog credential rotation did not change contract revision")
	}
}

func TestStartupSQLUsesMountedSecretFiles(t *testing.T) {
	t.Parallel()

	attach := "ATTACH 'ducklake:postgres:' AS lake (DATA_PATH 's3://backups/team/')"
	sql := buildStartupSQL(&desiredLake{}, attach)
	for _, expected := range []string{
		"LOAD ducklake",
		"SET VARIABLE catalog_password =",
		"/var/run/plugin-duckdb/connection/catalogPassword",
		"PASSWORD getvariable('catalog_password')",
		"/var/run/plugin-duckdb/connection/storageSecretAccess",
		"SECRET getvariable('storage_secret_access')",
		attach + ";",
	} {
		if !strings.Contains(sql, expected) {
			t.Fatalf("startup SQL does not contain %q:\n%s", expected, sql)
		}
		if strings.Contains(sql, "INSTALL ") {
			t.Fatalf("startup SQL attempts a runtime extension install:\n%s", sql)
		}
	}
	for _, secret := range []string{"catalog-password-value", "storage-secret-value"} {
		if strings.Contains(sql, secret) {
			t.Fatalf("startup SQL contains credential value %q", secret)
		}
	}
	if strings.Contains(sql, "SECRET (SELECT") || strings.Contains(sql, "PASSWORD (SELECT") {
		t.Fatal("startup SQL places subqueries in DuckDB Secret parameters")
	}
}

func TestStartupSQLUsesCertifiedStorageCA(t *testing.T) {
	t.Parallel()

	desired := &desiredLake{storageCABundle: []byte("certified CA")}
	sql := buildStartupSQL(
		desired,
		"ATTACH 'ducklake:postgres:' AS lake (DATA_PATH 's3://backups/team/')",
	)
	for _, expected := range []string{
		"SET ca_cert_file = '/var/run/plugin-duckdb/connection/storageCABundle'",
		"SET enable_server_cert_verification = true",
	} {
		if !strings.Contains(sql, expected) {
			t.Fatalf("startup SQL does not contain %q:\n%s", expected, sql)
		}
	}
}

func TestValidateRejectsUnknownStorageBackend(t *testing.T) {
	t.Parallel()

	input := controller.ValidationInput{Instance: instanceWithParameters(
		`{"catalog":{"instanceRef":"postgres"},"storage":{"name":"lake","backend":"custom"}}`,
	)}
	if got := len((&Provider{}).Validate(input).Errors); got != 1 {
		t.Fatalf("validation errors = %d, want 1", got)
	}
}

func TestInitializationRevisionSeparatesImmutableJobInputs(t *testing.T) {
	t.Parallel()

	base := desiredLake{
		image:           "duckdb/duckdb:1.5.6",
		ducklakeVersion: "1.5.6",
		cluster:         "catalog",
		database:        "ducklake_test",
		role:            "ducklake_role_test",
		metadataSchema:  "ducklake_test",
		dataPath:        "s3://lakehouse/test/",
	}
	changed := base
	changed.image = "duckdb/duckdb:1.5.7"
	changed.ducklakeVersion = "1.5.7"

	baseName := initializationJobName("test-instance", &base)
	changedName := initializationJobName("test-instance", &changed)
	if baseName == changedName {
		t.Fatalf("different immutable revisions use the same Job name %q", baseName)
	}
	credentialRotation := base
	credentialRotation.storageAccessKey = "rotated"
	credentialRotation.storageSecretKey = "rotated"
	if got := initializationJobName("test-instance", &credentialRotation); got != baseName {
		t.Fatalf("credential rotation changed Job revision: got %q, want %q", got, baseName)
	}
	tlsRotation := base
	tlsRotation.storageCABundle = []byte("rotated CA")
	if got := initializationJobName("test-instance", &tlsRotation); got == baseName {
		t.Fatal("TLS CA rotation did not change initialization Job revision")
	}
	endpointRotation := base
	endpointRotation.storageEndpoint = "new-minio:9000"
	if got := initializationJobName("test-instance", &endpointRotation); got == baseName {
		t.Fatal("storage endpoint rotation did not change initialization Job revision")
	}
	if len(baseName) > 63 {
		t.Fatalf("initialization Job name exceeds DNS label limit: %q", baseName)
	}
}

func TestObserveInstanceHealthMetrics(t *testing.T) {
	t.Parallel()

	instance := instanceWithParameters(`{"catalog":{"cluster":"catalog"},"storage":{"name":"lake"}}`)
	instance.Name = "metrics-test"
	instance.Namespace = "team-a"
	ctx := controller.NewContext(t.Context(), nil, instance, "ducklake")
	desired := &desiredLake{image: "duckdb/duckdb:1.5.6", ducklakeVersion: "1.5.6"}

	observeInstance(ctx, desired, true, 1234)
	metrics := getProviderMetrics()
	if got := testutil.ToFloat64(metrics.initialized.WithLabelValues("team-a", "metrics-test")); got != 1 {
		t.Fatalf("initialized metric = %v, want 1", got)
	}
	if got := testutil.ToFloat64(metrics.lastVerified.WithLabelValues("team-a", "metrics-test")); got != 1234 {
		t.Fatalf("last verified metric = %v, want 1234", got)
	}

	observeInstance(ctx, desired, false, 0)
	if got := testutil.ToFloat64(metrics.available.WithLabelValues("team-a", "metrics-test")); got != 0 {
		t.Fatalf("available metric = %v, want 0", got)
	}
	forgetInstanceMetrics(ctx)
}

func TestReferenceIndexMapsOnlyAffectedInstances(t *testing.T) {
	t.Parallel()

	p := New()
	analytics := instanceWithParameters(`{"catalog":{"instanceRef":"catalog-a"},"storage":{"name":"lake-a"}}`)
	analytics.Name = "analytics"
	analytics.Namespace = "team-a"
	warehouse := instanceWithParameters(`{"catalog":{"cluster":"catalog-b"},"storage":{"name":"lake-b"}}`)
	warehouse.Name = "warehouse"
	warehouse.Namespace = "team-a"

	analyticsContext := controller.NewContext(t.Context(), nil, analytics, "ducklake")
	warehouseContext := controller.NewContext(t.Context(), nil, warehouse, "ducklake")
	var analyticsParams, warehouseParams definition.Parameters
	if err := analyticsContext.DecodeParameters(&analyticsParams); err != nil {
		t.Fatal(err)
	}
	if err := warehouseContext.DecodeParameters(&warehouseParams); err != nil {
		t.Fatal(err)
	}
	p.references.rememberParameters(
		analyticsContext, &analyticsParams, "lake-a-credentials", "lake-a-ca")
	p.references.rememberParameters(warehouseContext, &warehouseParams, "lake-b-credentials")

	assertRequests := func(requests []controllerRequest, want ...string) {
		t.Helper()
		names := make([]string, 0, len(requests))
		for _, request := range requests {
			names = append(names, request.Name)
		}
		sort.Strings(names)
		sort.Strings(want)
		if len(names) != len(want) {
			t.Fatalf("request names = %v, want %v", names, want)
		}
		for i := range want {
			if names[i] != want[i] {
				t.Fatalf("request names = %v, want %v", names, want)
			}
		}
	}

	assertRequests(p.enqueueReferencedCluster(t.Context(), &cnpgv1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "catalog-a", Namespace: "team-a"},
	}), "analytics")
	assertRequests(p.enqueueReferencedCatalogInstance(t.Context(), &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "catalog-a", Namespace: "team-a"},
	}), "analytics")
	assertRequests(p.enqueueReferencedStorage(t.Context(), &backupv1alpha1.BackupStorage{
		ObjectMeta: metav1.ObjectMeta{Name: "lake-b", Namespace: "team-a"},
	}), "warehouse")
	assertRequests(p.enqueueReferencedSecret(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "lake-a-credentials", Namespace: "team-a"},
	}), "analytics")
	assertRequests(p.enqueueReferencedSecret(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "lake-a-ca", Namespace: "team-a"},
	}), "analytics")
	assertRequests(p.enqueueReferencedStorage(t.Context(), &backupv1alpha1.BackupStorage{
		ObjectMeta: metav1.ObjectMeta{Name: "unrelated", Namespace: "team-a"},
	}))
	assertRequests(p.enqueueRestoreTarget(t.Context(), &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "analytics-restore", Namespace: "team-a"},
		Spec: backupv1alpha1.RestoreSpec{
			InstanceRef: commonv1alpha1.ObjectRef{Name: "analytics"},
		},
	}), "analytics")

	p.references.forget(analyticsContext)
	assertRequests(p.enqueueReferencedSecret(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "lake-a-credentials", Namespace: "team-a"},
	}))
}

type controllerRequest = reconcile.Request

func instanceWithParameters(raw string) *corev1alpha1.Instance {
	return &corev1alpha1.Instance{
		Spec: corev1alpha1.InstanceSpec{
			Parameters: &runtime.RawExtension{Raw: []byte(raw)},
		},
	}
}
