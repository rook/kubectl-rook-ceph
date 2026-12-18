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

package k8sutil

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestGetRunningPod(t *testing.T) {
	ctx := context.Background()
	ns := "openshift-storage"
	selector := "app=rook-ceph-operator"

	t.Run("missing", func(t *testing.T) {
		_, err := GetRunningPod(ctx, fake.NewSimpleClientset(), ns, selector)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no pod with labels matching")
	})

	t.Run("running", func(t *testing.T) {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "rook-ceph-operator-abc",
				Namespace: ns,
				Labels:    map[string]string{"app": "rook-ceph-operator"},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		}
		got, err := GetRunningPod(ctx, fake.NewSimpleClientset(pod), ns, selector)
		require.NoError(t, err)
		assert.Equal(t, pod.Name, got.Name)
	})
}
