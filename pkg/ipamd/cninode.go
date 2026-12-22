// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//     http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

package ipamd

import (
	"context"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/eniconfig"
	rc "github.com/aws/amazon-vpc-resource-controller-k8s/apis/vpcresources/v1alpha1"
)

// Node names can be reused while the old instance and its CNINode still exist.
func reconcileCNINodeFeatures(ctx context.Context, k client.Client, nodeName, instanceID string, customNetworking, canRequestTrunk bool) error {
	key := client.ObjectKey{Name: nodeName}
	var node corev1.Node
	if err := k.Get(ctx, key, &node); err != nil {
		return err
	}
	if node.DeletionTimestamp != nil || node.UID == "" || instanceID == "" ||
		!strings.HasPrefix(node.Spec.ProviderID, "aws://") || !strings.HasSuffix(node.Spec.ProviderID, "/"+instanceID) {
		return nil
	}

	var cni rc.CNINode
	if err := k.Get(ctx, key, &cni); err != nil {
		return err
	}
	if cni.DeletionTimestamp != nil || !metav1.IsControlledBy(&cni, &node) {
		return nil
	}
	if cni.Spec.ManagedBy != "" && cni.Spec.ManagedBy != rc.ManagedByVPCResourceController {
		return nil
	}

	if !canRequestTrunk && !lo.ContainsBy(cni.Spec.Features, func(f rc.Feature) bool {
		return f.Name == rc.SecurityGroupsForPods
	}) {
		return nil
	}

	features := lo.Reject(cni.Spec.Features, func(f rc.Feature, _ int) bool {
		return f.Name == rc.SecurityGroupsForPods || f.Name == rc.CustomNetworking
	})
	if customNetworking {
		name, err := eniconfig.GetNodeSpecificENIConfigName(node)
		if err != nil {
			// An ENIConfig resolution error must not drop the SGP feature below; keep the current value.
			features = append(features, lo.Filter(cni.Spec.Features, func(f rc.Feature, _ int) bool {
				return f.Name == rc.CustomNetworking
			})...)
		} else if name != "" && name != eniconfig.EniConfigDefault {
			features = append(features, rc.Feature{Name: rc.CustomNetworking, Value: name})
		}
	}
	features = append(features, rc.Feature{Name: rc.SecurityGroupsForPods})
	if lo.ElementsMatch(features, cni.Spec.Features) {
		return nil
	}

	patch := client.MergeFromWithOptions(cni.DeepCopy(), client.MergeFromWithOptimisticLock{})
	cni.Spec.Features = features
	return k.Patch(ctx, &cni, patch)
}
