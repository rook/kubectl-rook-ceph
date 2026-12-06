/*
Copyright 2023 The Rook Authors. All rights reserved.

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
	"encoding/json"
	"fmt"

	"github.com/pkg/errors"
	"github.com/rook/kubectl-rook-ceph/pkg/crds"
	"github.com/rook/kubectl-rook-ceph/pkg/k8sutil"
	"github.com/rook/kubectl-rook-ceph/pkg/logging"
	"github.com/rook/kubectl-rook-ceph/pkg/mons"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

type CustomResource struct {
	Group         string
	Version       string
	Resource      string
	ClusterScoped bool
}

func RestoreCrd(ctx context.Context, k8sclientset *k8sutil.Clientsets, operatorNamespace, clusterNamespace,
	groupName, versionResource, operatorName string, customResources []CustomResource, args []string,
) {
	RestoreCrdWithScope(ctx, k8sclientset, operatorNamespace, clusterNamespace, groupName, versionResource, operatorName, customResources, false, args)
}

func RestoreCrdWithScope(ctx context.Context, k8sclientset *k8sutil.Clientsets, operatorNamespace, clusterNamespace,
	groupName, versionResource, operatorName string, customResources []CustomResource, clusterScoped bool, args []string,
) {
	crd := args[0]

	var crName string
	var crdResource unstructured.Unstructured
	if len(args) == 2 {
		crName = args[1]
	}

	logging.Info("Detecting which resources to restore for crd %q", crd)
	var crdList []unstructured.Unstructured
	var err error
	if clusterScoped {
		crdList, err = k8sclientset.ListClusterScopedResourcesDynamically(ctx, groupName, versionResource, crd)
	} else {
		crdList, err = k8sclientset.ListResourcesDynamically(ctx, groupName, versionResource, crd, clusterNamespace)
	}
	if err != nil {
		logging.Fatal(fmt.Errorf("failed to list resources for crd %v", err))
	}
	if len(crdList) == 0 {
		logging.Info("No CRDs found to restore")
		return
	}

	for _, cr := range crdList {
		if cr.GetDeletionTimestamp() != nil && (crName == "" || crName == cr.GetName()) {
			crName = cr.GetName()
			crdResource = *cr.DeepCopy()
			break
		}
	}

	if crName == "" {
		logging.Info("Nothing to do here, no %q resources in deleted state", crd)
		return
	}

	logging.Info("Restoring CR %s", crName)
	var answer string
	logging.Warning("The resource %s was found deleted. Do you want to restore it? yes | no\n", crName)
	// Ignored: with ROOK_PLUGIN_SKIP_PROMPTS there may be no input to read,
	// and a failed read is otherwise rejected below.
	_, _ = fmt.Scanf("%s", &answer)
	err = mons.PromptToContinueOrCancel("yes", answer)
	if err != nil {
		logging.Fatal(fmt.Errorf("restoring the resource %s cancelled", crName))
	}
	logging.Info("Proceeding with restoring deleting CR")

	logging.Info("Scaling down the operator")
	err = k8sutil.SetDeploymentScale(ctx, k8sclientset.Kube, operatorNamespace, operatorName, 0)
	if err != nil {
		deploy, er := k8sutil.GetDeployment(ctx, k8sclientset.Kube, operatorNamespace, operatorName)
		if er != nil && !apierrors.IsNotFound(er) {
			logging.Fatal(er)
		}
		if deploy.Status.ReadyReplicas != 0 {
			logging.Fatal(fmt.Errorf("failed to scale down the operator deployment. %v", err))
		}
	}

	webhookConfigName := "rook-ceph-webhook"
	logging.Info("Deleting validating webhook %s if present", webhookConfigName)
	err = k8sclientset.Kube.AdmissionregistrationV1().ValidatingWebhookConfigurations().Delete(ctx, webhookConfigName, v1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		logging.Fatal(fmt.Errorf("failed to delete validating webhook %s. %v", webhookConfigName, err))
	}

	removeOwnerRefOfUID(ctx, k8sclientset, operatorNamespace, clusterNamespace, string(crdResource.GetUID()), customResources)

	logging.Info("Removing finalizers from %s/%s", crd, crName)

	jsonPatchData, _ := json.Marshal(crds.DefaultResourceRemoveFinalizers)
	if clusterScoped {
		err = k8sclientset.PatchClusterScopedResourcesDynamically(ctx, groupName, versionResource, crd, crName, types.MergePatchType, jsonPatchData)
	} else {
		err = k8sclientset.PatchResourcesDynamically(ctx, groupName, versionResource, crd, clusterNamespace, crName, types.MergePatchType, jsonPatchData)
	}
	if err != nil {
		logging.Fatal(fmt.Errorf("failed to update resource %q for crd. %v", crName, err))
	}

	crdResource.SetResourceVersion("")
	crdResource.SetUID("")
	crdResource.SetSelfLink("")
	crdResource.SetCreationTimestamp(v1.Time{})
	crdResource.SetOwnerReferences(nil)
	crdResource.SetDeletionTimestamp(nil)
	unstructured.RemoveNestedField(crdResource.Object, "metadata", "deletionGracePeriodSeconds")
	crdResource.SetManagedFields(nil)
	logging.Info("Re-creating the CR %s from dynamic resource", crd)
	if clusterScoped {
		_, err = k8sclientset.CreateClusterScopedResourcesDynamically(ctx, groupName, versionResource, crd, &crdResource)
	} else {
		_, err = k8sclientset.CreateResourcesDynamically(ctx, groupName, versionResource, crd, &crdResource, clusterNamespace)
	}
	if err != nil {
		logging.Fatal(fmt.Errorf("failed to create updated resource %q for crd. %v", crName, err))
	}

	logging.Info("Scaling up the operator")
	err = k8sutil.SetDeploymentScale(ctx, k8sclientset.Kube, operatorNamespace, operatorName, 1)
	if err != nil {
		logging.Fatal(errors.Wrapf(err, "Operator pod still being scaled up"))
	}

	logging.Info("CR is successfully restored. Please watch the operator logs and check the crd")
}

func RestoreDeletedClusterScopedCR(ctx context.Context, k8sclientset *k8sutil.Clientsets, groupName, version, resource string) {
	logging.Info("Checking if %s needs to be restored", resource)
	crdList, err := k8sclientset.ListClusterScopedResourcesDynamically(ctx, groupName, version, resource)
	if err != nil {
		logging.Warning("Failed to list %s: %v", resource, err)
		return
	}

	for _, cr := range crdList {
		if cr.GetDeletionTimestamp() == nil {
			continue
		}
		crName := cr.GetName()
		logging.Info("Restoring deleted %s/%s", resource, crName)

		jsonPatchData, _ := json.Marshal(crds.DefaultResourceRemoveFinalizers)
		if err := k8sclientset.PatchClusterScopedResourcesDynamically(ctx, groupName, version, resource, crName, types.MergePatchType, jsonPatchData); err != nil {
			logging.Fatal(fmt.Errorf("failed to remove finalizers from %s/%s: %v", resource, crName, err))
		}

		newCR := cr.DeepCopy()
		newCR.SetResourceVersion("")
		newCR.SetUID("")
		newCR.SetSelfLink("")
		newCR.SetCreationTimestamp(v1.Time{})
		newCR.SetOwnerReferences(nil)
		newCR.SetDeletionTimestamp(nil)
		unstructured.RemoveNestedField(newCR.Object, "metadata", "deletionGracePeriodSeconds")
		newCR.SetManagedFields(nil)

		if _, err := k8sclientset.CreateClusterScopedResourcesDynamically(ctx, groupName, version, resource, newCR); err != nil {
			logging.Fatal(fmt.Errorf("failed to re-create %s/%s: %v", resource, crName, err))
		}
		logging.Info("%s/%s restored successfully", resource, crName)
		break
	}
}

func DeleteNamespacedCRForReCreation(ctx context.Context, k8sclientset *k8sutil.Clientsets, namespace, groupName, version, resource, name string) {
	logging.Info("Deleting %s/%s for clean re-creation by operator", resource, name)

	items, err := k8sclientset.ListResourcesDynamically(ctx, groupName, version, resource, namespace)
	if err != nil {
		logging.Warning("Failed to list %s: %v", resource, err)
		return
	}

	for _, item := range items {
		if item.GetName() != name {
			continue
		}
		jsonPatchData, _ := json.Marshal(crds.DefaultResourceRemoveFinalizers)
		if err := k8sclientset.PatchResourcesDynamically(ctx, groupName, version, resource, namespace, name, types.MergePatchType, jsonPatchData); err != nil {
			logging.Warning("Failed to remove finalizers from %s/%s: %v", resource, name, err)
		}
		if err := k8sclientset.DeleteResourcesDynamically(ctx, groupName, version, resource, namespace, name); err != nil {
			logging.Warning("Failed to delete %s/%s: %v", resource, name, err)
		}
		logging.Info("%s/%s deleted, will be re-created by operator on scale-up", resource, name)
		return
	}
	logging.Info("No %s/%s found to delete", resource, name)
}

func removeOwnerRefOfUID(ctx context.Context, k8sclientset *k8sutil.Clientsets, operatorNamespace, clusterNamespace, targetUID string, customResources []CustomResource) {
	logging.Info("Removing ownerreferences from resources with matching uid %s", targetUID)

	for _, crd := range customResources {
		gvr := schema.GroupVersionResource{
			Group:    crd.Group,
			Version:  crd.Version,
			Resource: crd.Resource,
		}

		var crList []unstructured.Unstructured
		var err error
		if crd.ClusterScoped {
			crList, err = k8sclientset.ListClusterScopedResourcesDynamically(ctx, crd.Group, crd.Version, crd.Resource)
		} else {
			crList, err = k8sclientset.ListResourcesDynamically(ctx, crd.Group, crd.Version, crd.Resource, clusterNamespace)
		}
		if err != nil {
			logging.Warning("Failed to list %s: %v", crd.Resource, err)
			continue
		}

		for _, cr := range crList {
			updated := false
			owners := cr.GetOwnerReferences()
			newOwners := []v1.OwnerReference{}

			for _, owner := range owners {
				if string(owner.UID) != targetUID {
					newOwners = append(newOwners, owner)
				} else {
					updated = true
				}
			}

			if updated {
				logging.Info("Removing ownerReference for %s/%s", crd.Resource, cr.GetName())
				cr.SetOwnerReferences(newOwners)

				var updateErr error
				if crd.ClusterScoped {
					_, updateErr = k8sclientset.Dynamic.Resource(gvr).Update(ctx, &cr, v1.UpdateOptions{})
				} else {
					_, updateErr = k8sclientset.Dynamic.Resource(gvr).Namespace(clusterNamespace).Update(ctx, &cr, v1.UpdateOptions{})
				}
				if updateErr != nil {
					logging.Fatal(fmt.Errorf("failed to update ownerReferences for %s/%s: %v", crd.Resource, cr.GetName(), updateErr))
				}
			}
		}
	}
	secrets, err := k8sclientset.Kube.CoreV1().Secrets(clusterNamespace).List(ctx, v1.ListOptions{})
	if err != nil {
		logging.Fatal(errors.Wrapf(err, "Failed to list secrets"))
	}

	for _, secret := range secrets.Items {
		for _, owner := range secret.OwnerReferences {
			if string(owner.UID) == targetUID {
				logging.Info("Removing owner references for secret %s", secret.Name)
				// Remove ownerReferences.
				secret.OwnerReferences = nil

				// Update the Secret without ownerReferences.
				_, err := k8sclientset.Kube.CoreV1().Secrets(clusterNamespace).Update(ctx, &secret, v1.UpdateOptions{})
				if err != nil {
					logging.Fatal(errors.Wrapf(err, "failed to update ownerReferences for secret %s", secret.Name))
				}
				logging.Info("Removed ownerReference for Secret: %s\n", secret.Name)
			}
		}
	}

	cms, err := k8sclientset.Kube.CoreV1().ConfigMaps(clusterNamespace).List(ctx, v1.ListOptions{})
	if err != nil {
		logging.Fatal(errors.Wrapf(err, "Failed to list configMaps"))
	}

	for _, cm := range cms.Items {
		for _, owner := range cm.OwnerReferences {
			if string(owner.UID) == targetUID {
				logging.Info("Removing owner references for configmaps %s", cm.Name)
				// Remove ownerReferences.
				cm.OwnerReferences = nil

				// Update the Secret without ownerReferences.
				_, err := k8sclientset.Kube.CoreV1().ConfigMaps(clusterNamespace).Update(ctx, &cm, v1.UpdateOptions{})
				if err != nil {
					logging.Fatal(errors.Wrapf(err, "failed to update ownerReferences for configmaps %s", cm.Name))
				}
				logging.Info("Removed ownerReference for configmap: %s\n", cm.Name)
			}
		}
	}

	services, err := k8sclientset.Kube.CoreV1().Services(clusterNamespace).List(ctx, v1.ListOptions{})
	if err != nil {
		logging.Fatal(errors.Wrapf(err, "Failed to list services"))
	}

	for _, service := range services.Items {
		for _, owner := range service.OwnerReferences {
			if string(owner.UID) == targetUID {
				logging.Info("Removing owner references for service %s", service.Name)
				// Remove ownerReferences.
				service.OwnerReferences = nil

				// Update the Secret without ownerReferences.
				_, err := k8sclientset.Kube.CoreV1().Services(clusterNamespace).Update(ctx, &service, v1.UpdateOptions{})
				if err != nil {
					logging.Fatal(errors.Wrapf(err, "failed to update ownerReferences for service %s", service.Name))
				}
				logging.Info("Removed ownerReference for service: %s\n", service.Name)
			}
		}
	}

	deploys, err := k8sclientset.Kube.AppsV1().Deployments(clusterNamespace).List(ctx, v1.ListOptions{})
	if err != nil {
		logging.Fatal(errors.Wrapf(err, "Failed to list deployments"))
	}

	for _, deploy := range deploys.Items {
		for _, owner := range deploy.OwnerReferences {
			if string(owner.UID) == targetUID {
				logging.Info("Removing owner references for deployment %s", deploy.Name)
				// Remove ownerReferences.
				deploy.OwnerReferences = nil

				// Update the Secret without ownerReferences.
				_, err := k8sclientset.Kube.AppsV1().Deployments(clusterNamespace).Update(ctx, &deploy, v1.UpdateOptions{})
				if err != nil {
					logging.Fatal(errors.Wrapf(err, "failed to update ownerReferences for deployment %s", deploy.Name))
				}
				logging.Info("Removed ownerReference for deployment: %s\n", deploy.Name)
			}
		}
	}

	pvcs, err := k8sclientset.Kube.CoreV1().PersistentVolumeClaims(clusterNamespace).List(ctx, v1.ListOptions{})
	if err != nil {
		logging.Fatal(errors.Wrapf(err, "Failed to list pvc"))
	}

	for _, pvc := range pvcs.Items {
		for _, owner := range pvc.OwnerReferences {
			if string(owner.UID) == targetUID {
				logging.Info("Removing owner references for pvc %s", pvc.Name)
				// Remove ownerReferences.
				pvc.OwnerReferences = nil

				// Update the Secret without ownerReferences.
				_, err := k8sclientset.Kube.CoreV1().PersistentVolumeClaims(clusterNamespace).Update(ctx, &pvc, v1.UpdateOptions{})
				if err != nil {
					logging.Fatal(errors.Wrapf(err, "failed to update ownerReferences for pvc %s", pvc.Name))
				}
				logging.Info("Removed ownerReference for pvc: %s\n", pvc.Name)
			}
		}
	}
}
