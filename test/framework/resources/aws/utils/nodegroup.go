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

package utils

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v2"

	"github.com/aws/amazon-vpc-cni-k8s/pkg/vpc"
	"github.com/aws/amazon-vpc-cni-k8s/test/framework"
	k8sUtils "github.com/aws/amazon-vpc-cni-k8s/test/framework/resources/k8s/utils"
	"github.com/aws/amazon-vpc-cni-k8s/test/framework/utils"
	"github.com/aws/aws-sdk-go-v2/aws"
	autoscalingtypes "github.com/aws/aws-sdk-go-v2/service/autoscaling/types"
	cloudformationtypes "github.com/aws/aws-sdk-go-v2/service/cloudformation/types"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	CreateNodeGroupCFNTemplate        = "/testdata/amazon-eks-nodegroup.yaml"
	CreateManagedNodeGroupCFNTemplate = "/testdata/amazon-eks-managed-nodegroup.yaml"
	NodeImageIdSSMParam               = "/aws/service/eks/optimized-ami/%s/amazon-linux-2023/x86_64/standard/recommended/image_id"
	ManagedNodeGroupNameLabelKey      = "eks.amazonaws.com/nodegroup"
)

type NodeGroupProperties struct {
	// Required to verify the node is up and ready
	NgLabelKey string
	NgLabelVal string
	// ASG Size
	AsgSize       int
	NodeGroupName string
	// If custom networking is set then max pod
	// will be set on Kubelet extra arguments
	IsCustomNetworkingEnabled bool
	// Subnet where the node group will be created
	Subnet       []string
	InstanceType string
	KeyPairName  string

	NodeImageId string
}

type ClusterVPCConfig struct {
	PublicSubnetList   []string
	AvailZones         []string
	PublicRouteTableID string
	PrivateSubnetList  []string
}

type nodeConfig struct {
	APIVersion string         `yaml:"apiVersion"`
	Kind       string         `yaml:"kind"`
	Spec       nodeConfigSpec `yaml:"spec"`
}

type nodeConfigSpec struct {
	Cluster nodeConfigCluster `yaml:"cluster"`
	Kubelet nodeConfigKubelet `yaml:"kubelet"`
}

type nodeConfigCluster struct {
	Name                 string `yaml:"name"`
	APIServerEndpoint    string `yaml:"apiServerEndpoint"`
	CertificateAuthority string `yaml:"certificateAuthority"`
	CIDR                 string `yaml:"cidr"`
}

type nodeConfigKubelet struct {
	Config map[string]int `yaml:"config,omitempty"`
	Flags  []string       `yaml:"flags,omitempty"`
}

type AWSAuthMapRole struct {
	Groups   []string `yaml:"groups"`
	RoleArn  string   `yaml:"rolearn"`
	UserName string   `yaml:"username"`
}

// Create self managed node group stack
func CreateAndWaitTillSelfManagedNGReady(f *framework.Framework, properties NodeGroupProperties) error {
	templatePath := utils.GetProjectRoot() + CreateNodeGroupCFNTemplate
	templateBytes, err := os.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("failed to read from %s, %v", templatePath, err)
	}
	template := string(templateBytes)

	describeClusterOutput, err := f.CloudServices.EKS().DescribeCluster(context.TODO(), f.Options.ClusterName)
	if err != nil {
		return fmt.Errorf("failed to describe cluster %s: %v", f.Options.ClusterName, err)
	}

	cluster := describeClusterOutput.Cluster
	if cluster.CertificateAuthority == nil || serviceCIDR(cluster.KubernetesNetworkConfig) == "" {
		return fmt.Errorf("cluster %s has no certificate authority or service CIDR for the node config", f.Options.ClusterName)
	}
	maxPods := 0
	if properties.IsCustomNetworkingEnabled {
		limit, _ := vpc.GetInstance(properties.InstanceType)
		maxPods = (limit.ENILimit-1)*(limit.IPv4Limit-1) + 2
	}
	userData, err := selfManagedNodeUserData(nodeConfigCluster{
		Name:                 f.Options.ClusterName,
		APIServerEndpoint:    aws.ToString(cluster.Endpoint),
		CertificateAuthority: aws.ToString(cluster.CertificateAuthority.Data),
		CIDR:                 serviceCIDR(cluster.KubernetesNetworkConfig),
	}, fmt.Sprintf("--node-labels=%s=%s", properties.NgLabelKey, properties.NgLabelVal), maxPods)
	if err != nil {
		return err
	}

	nodeK8sVersion := f.Options.NgK8SVersion
	if nodeK8sVersion == "" {
		nodeK8sVersion = aws.ToString(cluster.Version)
	}

	asgSizeString := strconv.Itoa(properties.AsgSize)

	createNgStackParams := []cloudformationtypes.Parameter{
		{
			ParameterKey:   aws.String("ClusterName"),
			ParameterValue: aws.String(f.Options.ClusterName),
		},
		{
			ParameterKey:   aws.String("VpcId"),
			ParameterValue: aws.String(f.Options.AWSVPCID),
		},
		{
			ParameterKey:   aws.String("Subnets"),
			ParameterValue: aws.String(strings.Join(properties.Subnet, ",")),
		},
		{
			ParameterKey:   aws.String("ClusterControlPlaneSecurityGroup"),
			ParameterValue: aws.String(describeClusterOutput.Cluster.ResourcesVpcConfig.SecurityGroupIds[0]),
		},
		{
			ParameterKey:   aws.String("NodeGroupName"),
			ParameterValue: aws.String(properties.NodeGroupName),
		},
		{
			ParameterKey:   aws.String("NodeImageIdSSMParam"),
			ParameterValue: aws.String(fmt.Sprintf(NodeImageIdSSMParam, nodeK8sVersion)),
		},
		{
			ParameterKey:   aws.String("NodeAutoScalingGroupMinSize"),
			ParameterValue: aws.String(asgSizeString),
		},
		{
			ParameterKey:   aws.String("NodeAutoScalingGroupDesiredCapacity"),
			ParameterValue: aws.String(asgSizeString),
		},
		{
			ParameterKey:   aws.String("NodeAutoScalingGroupMaxSize"),
			ParameterValue: aws.String(asgSizeString),
		},
		{
			ParameterKey:   aws.String("NodeInstanceType"),
			ParameterValue: aws.String(properties.InstanceType),
		},
		{
			ParameterKey:   aws.String("NodeUserData"),
			ParameterValue: aws.String(userData),
		},
		{
			ParameterKey:   aws.String("KeyName"),
			ParameterValue: aws.String(properties.KeyPairName),
		},
		{
			ParameterKey:   aws.String("DisableIMDSv1"),
			ParameterValue: aws.String("true"),
		},
	}

	if properties.NodeImageId != "" {
		createNgStackParams = append(createNgStackParams, cloudformationtypes.Parameter{
			ParameterKey:   aws.String("NodeImageId"),
			ParameterValue: aws.String(properties.NodeImageId),
		})
	}

	describeStackOutput, err := f.CloudServices.CloudFormation().
		WaitTillStackCreated(context.TODO(), properties.NodeGroupName, createNgStackParams, template)
	if err != nil {
		return fmt.Errorf("failed to create node group cfn stack: %v", err)
	}

	var nodeInstanceRole string
	for _, stackOutput := range describeStackOutput.Stacks[0].Outputs {
		if *stackOutput.OutputKey == "NodeInstanceRole" {
			nodeInstanceRole = *stackOutput.OutputValue
		}
	}

	if nodeInstanceRole == "" {
		return fmt.Errorf("failed to find node instance role in stack %+v", describeStackOutput)
	}

	// Update the AWS Auth Config with the Node Instance Role
	awsAuth, err := f.K8sResourceManagers.ConfigMapManager().
		GetConfigMap("kube-system", "aws-auth")
	if err != nil {
		return fmt.Errorf("failed to find aws-auth configmap: %v", err)
	}

	updatedAWSAuth := awsAuth.DeepCopy()
	authMapRole := []AWSAuthMapRole{
		{
			Groups:   []string{"system:bootstrappers", "system:nodes"},
			RoleArn:  nodeInstanceRole,
			UserName: "system:node:{{EC2PrivateDNSName}}",
		},
	}
	yamlBytes, err := yaml.Marshal(authMapRole)

	updatedAWSAuth.Data["mapRoles"] = updatedAWSAuth.Data["mapRoles"] + string(yamlBytes)

	err = f.K8sResourceManagers.ConfigMapManager().UpdateConfigMap(awsAuth, updatedAWSAuth)
	if err != nil {
		return fmt.Errorf("failed to update the auth config with new node's instance role: %v", err)
	}

	// Wait till the node group have joined the cluster and are ready
	err = f.K8sResourceManagers.NodeManager().
		WaitTillNodesReady(properties.NgLabelKey, properties.NgLabelVal, properties.AsgSize)
	if err != nil {
		return fmt.Errorf("failed to list nodegroup with label key %s:%v: %v",
			properties.NgLabelKey, properties.NgLabelVal, err)
	}

	return nil
}

func serviceCIDR(cfg *ekstypes.KubernetesNetworkConfigResponse) string {
	if cfg == nil {
		return ""
	}
	if cfg.ServiceIpv6Cidr != nil {
		return *cfg.ServiceIpv6Cidr
	}
	return aws.ToString(cfg.ServiceIpv4Cidr)
}

// maxPods of 0 keeps nodeadm's instance-type default.
func selfManagedNodeUserData(cluster nodeConfigCluster, kubeletFlags string, maxPods int) (string, error) {
	cfg := nodeConfig{
		APIVersion: "node.eks.aws/v1alpha1",
		Kind:       "NodeConfig",
		Spec: nodeConfigSpec{
			Cluster: cluster,
			Kubelet: nodeConfigKubelet{Flags: []string{kubeletFlags}},
		},
	}
	if maxPods > 0 {
		cfg.Spec.Kubelet.Config = map[string]int{"maxPods": maxPods}
	}
	cfgYAML, err := yaml.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to marshal NodeConfig: %v", err)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/node.eks.aws"}})
	if err != nil {
		return "", err
	}
	if _, err := part.Write(cfgYAML); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	return fmt.Sprintf("MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n%s", mw.Boundary(), body.String()), nil
}

func DeleteAndWaitTillSelfManagedNGStackDeleted(f *framework.Framework, properties NodeGroupProperties) error {
	err := f.CloudServices.CloudFormation().WaitTillStackDeleted(context.TODO(), properties.NodeGroupName)
	if err != nil {
		return fmt.Errorf("failed to delete node group cfn stack: %v", err)
	}
	return nil
}

// Create managed node group stack
func CreateAndWaitTillManagedNGReady(f *framework.Framework, properties NodeGroupProperties) error {
	templatePath := utils.GetProjectRoot() + CreateManagedNodeGroupCFNTemplate
	templateBytes, err := os.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("failed to read from %s, %v", templatePath, err)
	}
	template := string(templateBytes)

	_, err = f.CloudServices.EKS().DescribeCluster(context.TODO(), f.Options.ClusterName)
	if err != nil {
		return fmt.Errorf("failed to describe cluster %s: %v", f.Options.ClusterName, err)
	}

	asgSizeString := strconv.Itoa(properties.AsgSize)

	createNgStackParams := []cloudformationtypes.Parameter{
		{
			ParameterKey:   aws.String("ClusterName"),
			ParameterValue: aws.String(f.Options.ClusterName),
		},
		{
			ParameterKey:   aws.String("Subnets"),
			ParameterValue: aws.String(strings.Join(properties.Subnet, ",")),
		},
		{
			ParameterKey:   aws.String("NodeGroupName"),
			ParameterValue: aws.String(properties.NodeGroupName),
		},
		{
			ParameterKey:   aws.String("NodeAutoScalingGroupMinSize"),
			ParameterValue: aws.String(asgSizeString),
		},
		{
			ParameterKey:   aws.String("NodeAutoScalingGroupDesiredCapacity"),
			ParameterValue: aws.String(asgSizeString),
		},
		{
			ParameterKey:   aws.String("NodeAutoScalingGroupMaxSize"),
			ParameterValue: aws.String(asgSizeString),
		},
		{
			ParameterKey:   aws.String("NodeInstanceType"),
			ParameterValue: aws.String(properties.InstanceType),
		},
	}

	_, err = f.CloudServices.CloudFormation().
		WaitTillStackCreated(context.TODO(), properties.NodeGroupName, createNgStackParams, template)
	if err != nil {
		return fmt.Errorf("failed to create node group cfn stack: %v", err)
	}

	// Wait till the node group have joined the cluster and are ready
	err = f.K8sResourceManagers.NodeManager().
		WaitTillNodesReady(ManagedNodeGroupNameLabelKey, properties.NodeGroupName, properties.AsgSize)
	if err != nil {
		return fmt.Errorf("failed to list nodegroup with label key %s:%v: %v",
			ManagedNodeGroupNameLabelKey, properties.NodeGroupName, err)
	}

	return nil
}

func GetClusterVPCConfig(f *framework.Framework) (*ClusterVPCConfig, error) {
	clusterConfig := &ClusterVPCConfig{
		PublicSubnetList:  []string{},
		AvailZones:        []string{},
		PrivateSubnetList: []string{},
	}

	if len(f.Options.PublicSubnets) > 0 {
		clusterConfig.PublicSubnetList = strings.Split(f.Options.PublicSubnets, ",")
	}
	if len(f.Options.PrivateSubnets) > 0 {
		clusterConfig.PrivateSubnetList = strings.Split(f.Options.PrivateSubnets, ",")
	}
	if len(f.Options.AvailabilityZones) > 0 {
		clusterConfig.AvailZones = strings.Split(f.Options.AvailabilityZones, ",")
	}
	if f.Options.PublicRouteTableID != "" {
		clusterConfig.PublicRouteTableID = f.Options.PublicRouteTableID
	}

	// user provided the info so we don't need to look it up
	if clusterConfig.PublicRouteTableID != "" && len(clusterConfig.PublicSubnetList) > 0 && len(clusterConfig.AvailZones) > 0 {
		return clusterConfig, nil
	}

	if clusterConfig.PublicRouteTableID != "" || len(clusterConfig.PublicSubnetList) > 0 ||
		len(clusterConfig.PrivateSubnetList) > 0 || len(clusterConfig.AvailZones) > 0 {
		return nil, fmt.Errorf("partial configuration, if supplying config via flags you need to provide at least public route table ID, public subnet list and availibility zone list")
	}

	describeClusterOutput, err := f.CloudServices.EKS().DescribeCluster(context.TODO(), f.Options.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("failed to describe cluster %s: %v", f.Options.ClusterName, err)
	}

	for _, subnet := range describeClusterOutput.Cluster.ResourcesVpcConfig.SubnetIds {
		describeRouteOutput, err := f.CloudServices.EC2().DescribeRouteTables(context.TODO(), subnet)
		if err != nil {
			return nil, fmt.Errorf("failed to describe subnet %s: %v", subnet, err)
		}

		isPublic := false
		for _, route := range describeRouteOutput.RouteTables[0].Routes {
			if route.GatewayId != nil && strings.Contains(*route.GatewayId, "igw-") {
				isPublic = true
				clusterConfig.PublicSubnetList = append(clusterConfig.PublicSubnetList, subnet)
				clusterConfig.PublicRouteTableID = *describeRouteOutput.RouteTables[0].RouteTableId
			}
		}
		if !isPublic {
			clusterConfig.PrivateSubnetList = append(clusterConfig.PrivateSubnetList, subnet)
		}
	}

	uniqueAZ := map[string]bool{}
	for _, subnet := range clusterConfig.PublicSubnetList {
		describeSubnet, err := f.CloudServices.EC2().DescribeSubnets(context.TODO(), []string{subnet})
		if err != nil {
			return nil, fmt.Errorf("failed to describe the subnet %s: %v", subnet, err)
		}
		if ok := uniqueAZ[*describeSubnet.Subnets[0].AvailabilityZone]; !ok {
			uniqueAZ[*describeSubnet.Subnets[0].AvailabilityZone] = true
			clusterConfig.AvailZones =
				append(clusterConfig.AvailZones, *describeSubnet.Subnets[0].AvailabilityZone)
		}
	}

	return clusterConfig, nil
}

func TerminateInstances(f *framework.Framework) error {
	nodeList, err := f.K8sResourceManagers.NodeManager().GetNodes(f.Options.NgNameLabelKey, f.Options.NgNameLabelVal)
	if err != nil {
		return fmt.Errorf("failed to get list of nodes created: %v", err)
	}
	if len(nodeList.Items) == 0 {
		return nil
	}

	// Recycle every ASG backing the labeled nodes, not just the first node's.
	// Recycling one ASG orphans other nodegroups' instances (stale networking, ENIs
	// that pin test subnets/SGs) and scaling it to the TOTAL node count inflates it.
	asgNames := map[string]struct{}{}
	var instanceIDs []string
	for _, node := range nodeList.Items {
		instanceID := k8sUtils.GetInstanceIDFromNode(node)
		instanceIDs = append(instanceIDs, instanceID)
		asgName, err := f.CloudServices.AutoScaling().GetASGForInstance(context.TODO(), instanceID)
		if err != nil {
			return fmt.Errorf("failed to find ASG for instance %s: %v", instanceID, err)
		}
		asgNames[asgName] = struct{}{}
	}

	// Record each ASG's own desired capacity before scale-down and restore exactly
	// that; deriving capacity from node counts mixes nodegroups.
	originalDesired := map[string]int32{}
	for asgName := range asgNames {
		asgs, derr := f.CloudServices.AutoScaling().DescribeAutoScalingGroup(context.TODO(), asgName)
		if derr != nil || len(asgs) == 0 {
			return fmt.Errorf("failed to describe ASG %s: %v", asgName, derr)
		}
		originalDesired[asgName] = aws.ToInt32(asgs[0].DesiredCapacity)
	}

	// Scale every ASG to 0 first (concurrent drain), then wait on each.
	for asgName := range asgNames {
		fmt.Printf("scaling ASG %s to 0 (recycle)\n", asgName)
		if err := f.CloudServices.AutoScaling().SetDesiredCapacity(context.TODO(), asgName, 0); err != nil {
			return fmt.Errorf("failed to set desired capacity to 0 on %s: %v", asgName, err)
		}
	}

	// Terminating instances linger in the Instances list until reaped, so wait for
	// zero InService rather than an empty list.
	for asgName := range asgNames {
		var lastErr error
		if err := wait.PollUntilContextTimeout(context.TODO(), 10*time.Second, 10*time.Minute, true, func(ctx context.Context) (bool, error) {
			asgs, derr := f.CloudServices.AutoScaling().DescribeAutoScalingGroup(ctx, asgName)
			if derr != nil || len(asgs) == 0 {
				lastErr = derr
				return false, nil
			}
			for _, inst := range asgs[0].Instances {
				if inst.LifecycleState == autoscalingtypes.LifecycleStateInService {
					return false, nil
				}
			}
			return true, nil
		}); err != nil {
			if lastErr != nil {
				return fmt.Errorf("timed out waiting for ASG %s to scale to 0 (last describe error: %v): %v", asgName, lastErr, err)
			}
			return fmt.Errorf("timed out waiting for ASG %s to scale to 0: %v", asgName, err)
		}
	}

	// Force-delete stale Node objects so the scheduler/aws-node don't wait on wedged kubelets.
	zero := int64(0)
	opts := &client.DeleteOptions{GracePeriodSeconds: &zero, PropagationPolicy: func() *metav1.DeletionPropagation {
		p := metav1.DeletePropagationBackground
		return &p
	}()}
	for i := range nodeList.Items {
		_ = f.K8sResourceManagers.NodeManager().DeleteNode(&nodeList.Items[i], opts)
	}

	// Scale every ASG back to its own original desired capacity, then wait on each.
	for asgName, desired := range originalDesired {
		fmt.Printf("scaling ASG %s back to %d\n", asgName, desired)
		if err := f.CloudServices.AutoScaling().SetDesiredCapacity(context.TODO(), asgName, desired); err != nil {
			return fmt.Errorf("failed to set desired capacity back to %d on %s: %v", desired, asgName, err)
		}
	}

	for asgName, desired := range originalDesired {
		var lastErr error
		if err := wait.PollUntilContextTimeout(context.TODO(), 10*time.Second, 8*time.Minute, true, func(ctx context.Context) (bool, error) {
			asgs, derr := f.CloudServices.AutoScaling().DescribeAutoScalingGroup(ctx, asgName)
			if derr != nil || len(asgs) == 0 {
				lastErr = derr
				return false, nil
			}
			inService := int32(0)
			for _, inst := range asgs[0].Instances {
				if inst.LifecycleState == autoscalingtypes.LifecycleStateInService {
					inService++
				}
			}
			return inService >= desired, nil
		}); err != nil {
			if lastErr != nil {
				return fmt.Errorf("timed out waiting for ASG %s to return to %d InService instances (last describe error: %v): %v", asgName, desired, lastErr, err)
			}
			return fmt.Errorf("timed out waiting for ASG %s to return to %d InService instances: %v", asgName, desired, err)
		}
	}

	// Instances leaving InService still hold ENIs that block subnet and SG deletes until fully terminated.
	if err := f.CloudServices.EC2().WaitUntilInstancesTerminated(context.TODO(), instanceIDs, 10*time.Minute); err != nil {
		return fmt.Errorf("timed out waiting for recycled instances %v to terminate: %v", instanceIDs, err)
	}
	return nil
}
