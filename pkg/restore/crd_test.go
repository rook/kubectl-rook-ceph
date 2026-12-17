/*
Copyright 2026 The Rook Authors. All rights reserved.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

	http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package restore

import (
	"context"
	"testing"

	"github.com/rook/kubectl-rook-ceph/pkg/k8sutil"
	"github.com/stretchr/testify/assert"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

var testGVR = schema.GroupVersionResource{
	Group: "test.example.io", Version: "v1", Resource: "testresources",
}

func newFakeClientsets(gvrs map[schema.GroupVersionResource]string, objects ...runtime.Object) *k8sutil.Clientsets {
	dynClient := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(
		runtime.NewScheme(), gvrs, objects...,
	)
	return &k8sutil.Clientsets{
		Dynamic: dynClient,
	}
}

func newClusterScopedCR(name string, finalizers []string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "test.example.io/v1",
			"kind":       "TestResource",
			"metadata": map[string]interface{}{
				"name": name,
			},
		},
	}
	if finalizers != nil {
		obj.SetFinalizers(finalizers)
	}
	return obj
}

func newNamespacedCR(name, namespace string, finalizers []string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "test.example.io/v1",
			"kind":       "TestResource",
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": namespace,
			},
		},
	}
	if finalizers != nil {
		obj.SetFinalizers(finalizers)
	}
	return obj
}

func TestRestoreDeletedClusterScopedCR_SkipsHealthyCR(t *testing.T) {
	cr := newClusterScopedCR("healthy-cr", []string{"test.example.io/finalizer"})
	gvrs := map[schema.GroupVersionResource]string{testGVR: "TestResourceList"}
	clientsets := newFakeClientsets(gvrs, cr)

	RestoreDeletedClusterScopedCR(context.Background(), clientsets, "test.example.io", "v1", "testresources")

	items, err := clientsets.ListClusterScopedResourcesDynamically(context.Background(), "test.example.io", "v1", "testresources")
	assert.NoError(t, err)
	assert.Equal(t, 1, len(items))
	assert.Equal(t, "healthy-cr", items[0].GetName())
	assert.Equal(t, []string{"test.example.io/finalizer"}, items[0].GetFinalizers())
}

func TestRestoreDeletedClusterScopedCR_NoResources(t *testing.T) {
	gvrs := map[schema.GroupVersionResource]string{testGVR: "TestResourceList"}
	clientsets := newFakeClientsets(gvrs)

	RestoreDeletedClusterScopedCR(context.Background(), clientsets, "test.example.io", "v1", "testresources")

	items, err := clientsets.ListClusterScopedResourcesDynamically(context.Background(), "test.example.io", "v1", "testresources")
	assert.NoError(t, err)
	assert.Equal(t, 0, len(items))
}

func TestDeleteNamespacedCRForReCreation_DeletesNamedResource(t *testing.T) {
	cr := newNamespacedCR("internal", "test-ns", []string{"test.example.io/finalizer"})
	gvrs := map[schema.GroupVersionResource]string{testGVR: "TestResourceList"}
	clientsets := newFakeClientsets(gvrs, cr)

	DeleteNamespacedCRForReCreation(context.Background(), clientsets, "test-ns", "test.example.io", "v1", "testresources", "internal")

	items, err := clientsets.ListResourcesDynamically(context.Background(), "test.example.io", "v1", "testresources", "test-ns")
	assert.NoError(t, err)
	assert.Equal(t, 0, len(items))
}

func TestDeleteNamespacedCRForReCreation_SkipsNonMatchingResource(t *testing.T) {
	cr := newNamespacedCR("other", "test-ns", []string{"test.example.io/finalizer"})
	gvrs := map[schema.GroupVersionResource]string{testGVR: "TestResourceList"}
	clientsets := newFakeClientsets(gvrs, cr)

	DeleteNamespacedCRForReCreation(context.Background(), clientsets, "test-ns", "test.example.io", "v1", "testresources", "internal")

	items, err := clientsets.ListResourcesDynamically(context.Background(), "test.example.io", "v1", "testresources", "test-ns")
	assert.NoError(t, err)
	assert.Equal(t, 1, len(items))
	assert.Equal(t, "other", items[0].GetName())
}

func TestDeleteNamespacedCRForReCreation_NoResources(t *testing.T) {
	gvrs := map[schema.GroupVersionResource]string{testGVR: "TestResourceList"}
	clientsets := newFakeClientsets(gvrs)

	DeleteNamespacedCRForReCreation(context.Background(), clientsets, "test-ns", "test.example.io", "v1", "testresources", "internal")

	items, err := clientsets.ListResourcesDynamically(context.Background(), "test.example.io", "v1", "testresources", "test-ns")
	assert.NoError(t, err)
	assert.Equal(t, 0, len(items))
}

func TestDeleteNamespacedCRForReCreation_MultipleResources_OnlyDeletesNamed(t *testing.T) {
	cr1 := newNamespacedCR("internal", "test-ns", []string{"test.example.io/finalizer"})
	cr2 := newNamespacedCR("external", "test-ns", []string{"test.example.io/finalizer"})
	gvrs := map[schema.GroupVersionResource]string{testGVR: "TestResourceList"}
	clientsets := newFakeClientsets(gvrs, cr1, cr2)

	DeleteNamespacedCRForReCreation(context.Background(), clientsets, "test-ns", "test.example.io", "v1", "testresources", "internal")

	items, err := clientsets.ListResourcesDynamically(context.Background(), "test.example.io", "v1", "testresources", "test-ns")
	assert.NoError(t, err)
	assert.Equal(t, 1, len(items))
	assert.Equal(t, "external", items[0].GetName())
}
