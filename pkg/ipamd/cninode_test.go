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
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	rc "github.com/aws/amazon-vpc-resource-controller-k8s/apis/vpcresources/v1alpha1"
)

func featureObjects() (*corev1.Node, *rc.CNINode) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "node-b", Labels: map[string]string{"vpc.amazonaws.com/externalEniConfig": "config-b"}},
		Spec:       corev1.NodeSpec{ProviderID: "aws:///us-west-2a/i-b"},
	}
	return node, &rc.CNINode{ObjectMeta: metav1.ObjectMeta{
		Name: node.Name, OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(node, corev1.SchemeGroupVersion.WithKind("Node"))},
	}}
}

func featureClient(t *testing.T, objects ...client.Object) *fake.ClientBuilder {
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, rc.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...)
}

func TestReconcileCNINodeSkipsStaleTargets(t *testing.T) {
	now := metav1.Now()
	for _, tc := range []struct {
		name   string
		mutate func(*corev1.Node, *rc.CNINode)
	}{
		{"provider ID pending", func(n *corev1.Node, _ *rc.CNINode) { n.Spec.ProviderID = "" }},
		{"previous instance", func(n *corev1.Node, _ *rc.CNINode) { n.Spec.ProviderID = "aws:///us-west-2a/i-a" }},
		{"previous owner", func(_ *corev1.Node, c *rc.CNINode) { c.OwnerReferences[0].UID = "node-a" }},
		{"different manager", func(_ *corev1.Node, c *rc.CNINode) { c.Spec.ManagedBy = rc.ManagedByEKSAutoMode }},
		{"missing owner", func(_ *corev1.Node, c *rc.CNINode) { c.OwnerReferences = nil }},
		{"deleting Node", func(n *corev1.Node, _ *rc.CNINode) { n.DeletionTimestamp, n.Finalizers = &now, []string{"hold"} }},
		{"deleting CNINode", func(_ *corev1.Node, c *rc.CNINode) { c.DeletionTimestamp, c.Finalizers = &now, []string{"hold"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node, cni := featureObjects()
			tc.mutate(node, cni)
			k := featureClient(t, node, cni).Build()
			require.NoError(t, reconcileCNINodeFeatures(t.Context(), k, node.Name, "i-b", false, true))
			require.NoError(t, k.Get(t.Context(), client.ObjectKeyFromObject(node), cni))
			require.Empty(t, cni.Spec.Features)
		})
	}
}

func TestReconcileCNINodeFeatures(t *testing.T) {
	ctx := t.Context()
	node, cni := featureObjects()
	other := rc.Feature{Name: "Other", Value: "preserved"}
	sgp := rc.Feature{Name: rc.SecurityGroupsForPods}
	custom := rc.Feature{Name: rc.CustomNetworking, Value: "config-b"}
	cni.Spec.Features = []rc.Feature{{Name: rc.CustomNetworking, Value: "config-a"}, other}
	patches := 0
	k := featureClient(t, node).WithInterceptorFuncs(interceptor.Funcs{
		Patch: func(ctx context.Context, cl client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			patches++
			if patches == 1 {
				cni.Labels = map[string]string{"changed": "true"}
				require.NoError(t, cl.Update(ctx, cni))
			}
			return cl.Patch(ctx, obj, patch, opts...)
		},
	}).Build()
	reconcile := func() error { return reconcileCNINodeFeatures(ctx, k, node.Name, "i-b", true, true) }
	require.True(t, apierrors.IsNotFound(reconcile()))
	require.NoError(t, k.Create(ctx, cni))
	require.True(t, apierrors.IsConflict(reconcile()))
	require.NoError(t, reconcile())
	require.NoError(t, k.Get(ctx, client.ObjectKeyFromObject(node), cni))
	require.ElementsMatch(t, []rc.Feature{other, sgp, custom}, cni.Spec.Features)
	cni.Spec.Features = []rc.Feature{sgp, other, custom}
	require.NoError(t, k.Update(ctx, cni))
	require.NoError(t, reconcile())
	require.Equal(t, 2, patches)
	require.NoError(t, reconcileCNINodeFeatures(ctx, k, node.Name, "i-b", false, true))
	require.NoError(t, k.Get(ctx, client.ObjectKeyFromObject(node), cni))
	require.ElementsMatch(t, []rc.Feature{other, sgp}, cni.Spec.Features)
}
