package provider

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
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

func TestConnectionDetailsPublishesDuckLakeContract(t *testing.T) {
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
			"attachSpec":         []byte("ATTACH 'ducklake:postgres:' AS lake"),
			"catalogHost":        []byte("catalog-rw.team-a.svc"),
			"catalogPort":        []byte("5432"),
			"catalogUsername":    []byte("ducklake_analytics"),
			"catalogPassword":    []byte("password"),
			"metadataSchema":     []byte("ducklake_analytics"),
			"dataPath":           []byte("s3://lakehouse/analytics/"),
			"duckdbVersion":      []byte("1.5.6"),
			"storageAccessKeyId": []byte("access"),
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
}

func instanceWithParameters(raw string) *corev1alpha1.Instance {
	return &corev1alpha1.Instance{
		Spec: corev1alpha1.InstanceSpec{
			Parameters: &runtime.RawExtension{Raw: []byte(raw)},
		},
	}
}
