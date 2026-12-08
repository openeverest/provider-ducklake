package provider

import (
	"sync"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-ducklake/definition"
)

type referenceIndex struct {
	mu sync.RWMutex

	instances        map[types.NamespacedName]lakeReferences
	clusters         map[types.NamespacedName]map[types.NamespacedName]struct{}
	catalogInstances map[types.NamespacedName]map[types.NamespacedName]struct{}
	storages         map[types.NamespacedName]map[types.NamespacedName]struct{}
	secrets          map[types.NamespacedName]map[types.NamespacedName]struct{}
}

type lakeReferences struct {
	cluster         types.NamespacedName
	catalogInstance types.NamespacedName
	storage         types.NamespacedName
	secrets         []types.NamespacedName
}

func (r *referenceIndex) remember(c *controller.Context, desired *desiredLake) {
	r.rememberParameters(c, &desired.parameters, desired.storageSecretRef, desired.storageCASecretRef)
}

func (r *referenceIndex) rememberParameters(
	c *controller.Context,
	params *definition.Parameters,
	storageSecrets ...string,
) {
	instance := types.NamespacedName{Namespace: c.Namespace(), Name: c.Name()}
	cluster := params.Catalog.Cluster
	if cluster == "" {
		cluster = params.Catalog.InstanceRef
	}
	refs := lakeReferences{
		cluster: types.NamespacedName{Namespace: c.Namespace(), Name: cluster},
		storage: types.NamespacedName{Namespace: c.Namespace(), Name: params.Storage.Name},
	}
	if params.Catalog.InstanceRef != "" {
		refs.catalogInstance = types.NamespacedName{
			Namespace: c.Namespace(),
			Name:      params.Catalog.InstanceRef,
		}
	}
	for _, name := range storageSecrets {
		if name == "" {
			continue
		}
		refs.secrets = append(refs.secrets,
			types.NamespacedName{Namespace: c.Namespace(), Name: name})
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.init()
	r.forgetLocked(instance)
	r.instances[instance] = refs
	if refs.cluster.Name != "" {
		addReference(r.clusters, refs.cluster, instance)
	}
	if refs.catalogInstance.Name != "" {
		addReference(r.catalogInstances, refs.catalogInstance, instance)
	}
	if refs.storage.Name != "" {
		addReference(r.storages, refs.storage, instance)
	}
	for _, secret := range refs.secrets {
		addReference(r.secrets, secret, instance)
	}
}

func (r *referenceIndex) forget(c *controller.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.init()
	r.forgetLocked(types.NamespacedName{Namespace: c.Namespace(), Name: c.Name()})
}

func (r *referenceIndex) forgetLocked(instance types.NamespacedName) {
	refs, ok := r.instances[instance]
	if !ok {
		return
	}
	removeReference(r.clusters, refs.cluster, instance)
	removeReference(r.catalogInstances, refs.catalogInstance, instance)
	removeReference(r.storages, refs.storage, instance)
	for _, secret := range refs.secrets {
		removeReference(r.secrets, secret, instance)
	}
	delete(r.instances, instance)
}

func (r *referenceIndex) requestsForCluster(key types.NamespacedName) []reconcile.Request {
	return r.requestsFor(r.clusters, key)
}

func (r *referenceIndex) requestsForCatalogInstance(key types.NamespacedName) []reconcile.Request {
	return r.requestsFor(r.catalogInstances, key)
}

func (r *referenceIndex) requestsForStorage(key types.NamespacedName) []reconcile.Request {
	return r.requestsFor(r.storages, key)
}

func (r *referenceIndex) requestsForSecret(key types.NamespacedName) []reconcile.Request {
	return r.requestsFor(r.secrets, key)
}

func (r *referenceIndex) requestsFor(
	index map[types.NamespacedName]map[types.NamespacedName]struct{},
	key types.NamespacedName,
) []reconcile.Request {
	r.mu.RLock()
	defer r.mu.RUnlock()

	instances := index[key]
	requests := make([]reconcile.Request, 0, len(instances))
	for instance := range instances {
		requests = append(requests, reconcile.Request{NamespacedName: instance})
	}
	return requests
}

func (r *referenceIndex) init() {
	if r.instances == nil {
		r.instances = make(map[types.NamespacedName]lakeReferences)
	}
	if r.clusters == nil {
		r.clusters = make(map[types.NamespacedName]map[types.NamespacedName]struct{})
	}
	if r.catalogInstances == nil {
		r.catalogInstances = make(map[types.NamespacedName]map[types.NamespacedName]struct{})
	}
	if r.storages == nil {
		r.storages = make(map[types.NamespacedName]map[types.NamespacedName]struct{})
	}
	if r.secrets == nil {
		r.secrets = make(map[types.NamespacedName]map[types.NamespacedName]struct{})
	}
}

func addReference(
	index map[types.NamespacedName]map[types.NamespacedName]struct{},
	referenced, instance types.NamespacedName,
) {
	instances := index[referenced]
	if instances == nil {
		instances = make(map[types.NamespacedName]struct{})
		index[referenced] = instances
	}
	instances[instance] = struct{}{}
}

func removeReference(
	index map[types.NamespacedName]map[types.NamespacedName]struct{},
	referenced, instance types.NamespacedName,
) {
	instances := index[referenced]
	delete(instances, instance)
	if len(instances) == 0 {
		delete(index, referenced)
	}
}

func objectKey(obj client.Object) types.NamespacedName {
	return types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}
}
