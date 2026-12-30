#!/usr/bin/env bash

set -Euo pipefail

SCRIPT_DIR="$( cd "$( dirname "${BASH_SOURCE[0]}" )" >/dev/null 2>&1 && pwd )"
INTEGRATION_TEST_DIR="$SCRIPT_DIR"/../test/integration

source "$SCRIPT_DIR"/lib/common.sh
source "$SCRIPT_DIR"/lib/aws.sh
source "$SCRIPT_DIR"/lib/cluster.sh
source "$SCRIPT_DIR"/lib/hyperpod.sh
source "$SCRIPT_DIR"/lib/integration.sh
source "$SCRIPT_DIR"/lib/k8s.sh
source "$SCRIPT_DIR"/lib/performance_tests.sh

# Variables used in /lib/aws.sh
OS=$(go env GOOS)
ARCH=$(go env GOARCH)

: "${AWS_DEFAULT_REGION:=us-west-2}"
: "${K8S_VERSION:=""}"
: "${EKS_CLUSTER_VERSION:=""}"
: "${PROVISION:=true}"
: "${DEPROVISION:=true}"
: "${BUILD:=true}"
: "${RUN_CNI_INTEGRATION_TESTS:=true}"
: "${RUN_CONFORMANCE:=false}"
: "${RUN_KOPS_TEST:=false}"
: "${RUN_BOTTLEROCKET_TEST:=false}"
: "${RUN_PERFORMANCE_TESTS:=false}"
: "${KOPS_VERSION=v1.34.0-beta.1}"
: "${RUN_HYPERPOD_TEST:=false}"
: "${HYPERPOD_EKS_CLUSTER_NAME:=""}"
: "${HYPERPOD_NG_LABEL_KEY:=sagemaker.amazonaws.com/instance-group-name}"
: "${HYPERPOD_NG_LABEL_VAL:=""}"
: "${HYPERPOD_TEST_FOCUS:=HYPERPOD}"
# Set PROVISION_HYPERPOD=true to create (and with DEPROVISION=true delete) an EKS cluster and HyperPod cluster for the
# test, see scripts/lib/hyperpod.sh. Otherwise the HyperPod test runs against an existing cluster and never provisions
# or deletes it.
: "${PROVISION_HYPERPOD:=false}"

if [[ $RUN_HYPERPOD_TEST == true && $PROVISION_HYPERPOD != true ]]; then
    if [[ -z $HYPERPOD_EKS_CLUSTER_NAME || -z $HYPERPOD_NG_LABEL_VAL ]]; then
        echo "RUN_HYPERPOD_TEST requires HYPERPOD_EKS_CLUSTER_NAME and HYPERPOD_NG_LABEL_VAL (the HyperPod instance group to test), or PROVISION_HYPERPOD=true"
        exit 1
    fi
    PROVISION=false
    DEPROVISION=false
fi

if [[ -z $EKS_CLUSTER_VERSION || -z $K8S_VERSION ]]; then
    CLUSTER_INFO=$(eksctl utils describe-cluster-versions --region $AWS_DEFAULT_REGION)
    [[ -z $EKS_CLUSTER_VERSION ]] && EKS_CLUSTER_VERSION=$(echo "$CLUSTER_INFO" | jq -r '.clusterVersions[0].ClusterVersion')
    [[ -z $K8S_VERSION ]] && K8S_VERSION=$(echo "$CLUSTER_INFO" | jq -r '.clusterVersions[0].KubernetesPatchVersion')
    echo "EKS_CLUSTER_VERSION: $EKS_CLUSTER_VERSION"
    echo "K8S_VERSION: $K8S_VERSION"
fi

__cluster_created=0
__cluster_cleanup_attempted=0

on_error() {
    local error_status=$1

    echo "Error with exit code $error_status occurred on line $2"
    emit_cloudwatch_metric "error_occurred" "1" || true

    # Emit test-specific error metrics without preventing cleanup.
    if [[ $RUN_KOPS_TEST == true ]]; then
        emit_cloudwatch_metric "kops_test_status" "0" || true
    fi
    if [[ $RUN_BOTTLEROCKET_TEST == true ]]; then
        emit_cloudwatch_metric "bottlerocket_test_status" "0" || true
    fi
    if [[ $RUN_PERFORMANCE_TESTS == true ]]; then
        emit_cloudwatch_metric "performance_test_status" "0" || true
    fi

    # A subshell failure is raised again in the parent; only the parent deletes.
    if [[ $BASHPID -eq $$ && $__cluster_created -eq 1 && $__cluster_cleanup_attempted -eq 0 && "$DEPROVISION" == true ]]; then
        echo "Cluster was provisioned already. Deprovisioning it..."
        deprovision_cluster || true
    fi

    exit "$error_status"
}

# Cleanup is limited to ordinary command failures.
trap 'on_error $? $LINENO' ERR

# test specific config, results location
: "${TEST_ID:=$RANDOM}"
: "${TEST_BASE_DIR:=${SCRIPT_DIR}/cni-test}"
TEST_DIR=${TEST_BASE_DIR}/$(date "+%Y%M%d%H%M%S")-$TEST_ID
REPORT_DIR=${TEST_DIR}/report
TEST_CONFIG_DIR="$TEST_DIR/config"

# test cluster config location
# Pass in CLUSTER_ID to reuse a test cluster
: "${CLUSTER_ID:=$RANDOM}"
CLUSTER_NAME=cni-test-$CLUSTER_ID
if [[ $RUN_HYPERPOD_TEST == true && $PROVISION_HYPERPOD != true ]]; then
    CLUSTER_NAME=$HYPERPOD_EKS_CLUSTER_NAME
fi
TEST_CLUSTER_DIR=${TEST_BASE_DIR}/cluster-$CLUSTER_NAME
CLUSTER_MANAGE_LOG_PATH=$TEST_CLUSTER_DIR/cluster-manage.log
: "${CLUSTER_CONFIG:=${TEST_CLUSTER_DIR}/${CLUSTER_NAME}.yaml}"
: "${KUBECONFIG_PATH:=${TEST_CLUSTER_DIR}/kubeconfig}"

# shared binaries
: "${TESTER_DIR:=${SCRIPT_DIR}/aws-k8s-tester}"
: "${TESTER_PATH:=$TESTER_DIR/aws-k8s-tester}"
: "${KUBECTL_PATH:=kubectl}"
export PATH=${PATH}:$TESTER_DIR

LOCAL_GIT_VERSION=$(git rev-parse HEAD)
echo "Testing git repository at commit $LOCAL_GIT_VERSION"
TEST_IMAGE_VERSION=${IMAGE_VERSION:-$LOCAL_GIT_VERSION}
# We perform an upgrade to this manifest, with image replaced
: "${MANIFEST_CNI_VERSION:=master}"
BASE_CONFIG_PATH="$SCRIPT_DIR/../config/$MANIFEST_CNI_VERSION/aws-k8s-cni.yaml"
TEST_CONFIG_PATH="$TEST_CONFIG_DIR/aws-k8s-cni.yaml"
# The manifest image version is the image tag we need to replace in the
# aws-k8s-cni.yaml manifest
MANIFEST_IMAGE_VERSION=`grep "image:" $BASE_CONFIG_PATH | cut -d ":" -f3 | cut -d "\"" -f1 | head -1`

if [[ ! -f "$BASE_CONFIG_PATH" ]]; then
    echo "$BASE_CONFIG_PATH DOES NOT exist. Set \$MANIFEST_CNI_VERSION to an existing directory in ./config/"
    exit
fi

# double-check all our preconditions and requirements have been met
check_is_installed ginkgo
check_is_installed docker
check_is_installed aws
check_aws_credentials

: "${AWS_ACCOUNT_ID:=$(aws sts get-caller-identity --query Account --output text)}"
: "${AWS_ECR_REGISTRY:="$AWS_ACCOUNT_ID.dkr.ecr.$AWS_DEFAULT_REGION.amazonaws.com"}"
: "${AWS_ECR_REPO_NAME:="amazon-k8s-cni"}"
: "${IMAGE_NAME:="$AWS_ECR_REGISTRY/$AWS_ECR_REPO_NAME"}"
: "${AWS_INIT_ECR_REPO_NAME:="amazon-k8s-cni-init"}"
: "${INIT_IMAGE_NAME:="$AWS_ECR_REGISTRY/$AWS_INIT_ECR_REPO_NAME"}"
: "${ROLE_CREATE:=true}"
: "${ROLE_ARN:=""}"
: "${MNG_ROLE_ARN:=""}"
: "${BUILDX_BUILDER:="multi-arch-image-builder"}"

echo "Logging in to docker repo"
aws ecr get-login-password --region $AWS_DEFAULT_REGION | docker login --username AWS --password-stdin ${AWS_ECR_REGISTRY}
ensure_ecr_repo "$AWS_ACCOUNT_ID" "$AWS_ECR_REPO_NAME" "$AWS_DEFAULT_REGION"
ensure_ecr_repo "$AWS_ACCOUNT_ID" "$AWS_INIT_ECR_REPO_NAME" "$AWS_DEFAULT_REGION"

# Check to see if the image already exists in the ECR repository, and if
# not, check out the CNI source code for that image tag, build the CNI
# image and push it to the Docker repository

CNI_IMAGES_BUILD=false
if [[ $(aws ecr batch-get-image --repository-name=$AWS_ECR_REPO_NAME --image-ids imageTag=$TEST_IMAGE_VERSION \
--query 'images[].imageId.imageTag' --region "$AWS_DEFAULT_REGION") != "[]" ]]; then
    echo "Image $AWS_ECR_REPO_NAME:$TEST_IMAGE_VERSION already exists. Skipping image build."
else
    echo "Image $AWS_ECR_REPO_NAME:$TEST_IMAGE_VERSION does not exist in repository."
    ## $1=command, $2=args
    build_and_push_image "multi-arch-cni-build-push" "IMAGE=$IMAGE_NAME VERSION=$TEST_IMAGE_VERSION"
    CNI_IMAGES_BUILD=true
fi

if [[ $(aws ecr batch-get-image --repository-name=$AWS_INIT_ECR_REPO_NAME --image-ids imageTag=$TEST_IMAGE_VERSION \
--query 'images[].imageId.imageTag' --region "$AWS_DEFAULT_REGION") != "[]" ]]; then
    echo "Image $AWS_INIT_ECR_REPO_NAME:$TEST_IMAGE_VERSION already exists. Skipping image build."
else
    echo "Image $AWS_INIT_ECR_REPO_NAME:$TEST_IMAGE_VERSION does not exist in repository."
    ## $1=command, $2=args
    build_and_push_image "multi-arch-cni-init-build-push" "INIT_IMAGE=$INIT_IMAGE_NAME VERSION=$TEST_IMAGE_VERSION"
    CNI_IMAGES_BUILD=true
fi

# cleanup if we make docker build and push images
if [[ "$CNI_IMAGES_BUILD" == true ]]; then
    docker buildx rm "$BUILDX_BUILDER"
    if [[ $TEST_IMAGE_VERSION != "$LOCAL_GIT_VERSION" ]]; then
        popd
    fi
fi

echo "*******************************************************************************"
echo "Running $TEST_ID on $CLUSTER_NAME in $AWS_DEFAULT_REGION"
echo "+ Cluster config dir: $TEST_CLUSTER_DIR"
echo "+ Result dir:         $TEST_DIR"
echo "+ Tester:             $TESTER_PATH"
echo "+ Kubeconfig:         $KUBECONFIG_PATH"
echo "+ Cluster config:     $CLUSTER_CONFIG"
echo "+ AWS Account ID:     $AWS_ACCOUNT_ID"
echo "+ CNI image to test:  $IMAGE_NAME:$TEST_IMAGE_VERSION"
echo "+ CNI init container: $INIT_IMAGE_NAME:$TEST_IMAGE_VERSION"

mkdir -p "$TEST_DIR"
mkdir -p "$REPORT_DIR"
mkdir -p "$TEST_CLUSTER_DIR"
mkdir -p "$TEST_CONFIG_DIR"

START=$SECONDS
if [[ "$PROVISION" == true ]]; then
    START=$SECONDS
    if [[ "$RUN_KOPS_TEST" == true ]]; then
        up-kops-cluster
    elif [[ "$RUN_HYPERPOD_TEST" == true ]]; then
        up-hyperpod-cluster
    else
        up-test-cluster
    fi
else
    # Treat a reused cluster as active for error cleanup.
    __cluster_created=1
fi

UP_CLUSTER_DURATION=$((SECONDS - START))
echo "TIMELINE: Upping test cluster took $UP_CLUSTER_DURATION seconds."

# Fetch VPC_ID from created cluster
if [[ "$RUN_KOPS_TEST" == true ]]; then
    INSTANCE_ID=$(kubectl get nodes -l node-role.kubernetes.io/node -o jsonpath='{range .items[*]}{@.metadata.name}{"\n"}' | head -1)
    VPC_ID=$(aws ec2 describe-instances --instance-ids "$INSTANCE_ID" | jq -r '.Reservations[].Instances[].VpcId' )
else
    DESCRIBE_CLUSTER_OP=$(aws eks describe-cluster --name "$CLUSTER_NAME" --region "$AWS_DEFAULT_REGION")
    VPC_ID=$(echo "$DESCRIBE_CLUSTER_OP" | jq -r '.cluster.resourcesVpcConfig.vpcId')
fi

echo "Using VPC_ID: $VPC_ID"

if [[ $RUN_HYPERPOD_TEST == true ]]; then
    aws eks update-kubeconfig --name "$CLUSTER_NAME" --region "$AWS_DEFAULT_REGION" --kubeconfig "$KUBECONFIG_PATH"
    export KUBECONFIG=$KUBECONFIG_PATH
fi

echo "Using $BASE_CONFIG_PATH as a template"
cp "$BASE_CONFIG_PATH" "$TEST_CONFIG_PATH"

# Daemonset template
# Replace image value and tag in cni manifest and grep (to verify that replacement was successful)
echo "IMAGE NAME ${IMAGE_NAME} "
sed -i'.bak' "s,602401143452.dkr.ecr.us-west-2.amazonaws.com/amazon-k8s-cni,$IMAGE_NAME," "$TEST_CONFIG_PATH"
grep -r -q $IMAGE_NAME $TEST_CONFIG_PATH
echo "Replacing manifest image tag $MANIFEST_IMAGE_VERSION with image version of $TEST_IMAGE_VERSION"
sed -i'.bak' "s,:$MANIFEST_IMAGE_VERSION,:$TEST_IMAGE_VERSION," "$TEST_CONFIG_PATH"
grep -r -q $TEST_IMAGE_VERSION $TEST_CONFIG_PATH
sed -i'.bak' "s,602401143452.dkr.ecr.us-west-2.amazonaws.com/amazon-k8s-cni-init,$INIT_IMAGE_NAME," "$TEST_CONFIG_PATH"
grep -r -q $INIT_IMAGE_NAME $TEST_CONFIG_PATH
if [[ $RUN_HYPERPOD_TEST == true ]]; then
    # The HyperPod tests run with subnet discovery disabled, so secondary ENIs are created in the node's subnet
    sed -i'.bak' '/name: ENABLE_SUBNET_DISCOVERY/{n;s/value: "true"/value: "false"/}' "$TEST_CONFIG_PATH"
    grep -A1 "name: ENABLE_SUBNET_DISCOVERY" "$TEST_CONFIG_PATH" | grep -q 'value: "false"'
fi

echo "*******************************************************************************"
echo "Updating CNI to image $IMAGE_NAME:$TEST_IMAGE_VERSION"
echo "Updating CNI-INIT to image $INIT_IMAGE_NAME:$TEST_IMAGE_VERSION"
START=$SECONDS
if [[ $RUN_HYPERPOD_TEST == true && $PROVISION_HYPERPOD != true ]]; then
    # Only swap the images on an existing HyperPod cluster: its aws-node configuration (e.g. the SageMaker endpoint)
    # must be kept. A cluster provisioned for the test gets the manifest, since its add-on version may not match the
    # image (e.g. the health probe address).
    PREVIOUS_CNI_IMAGE=$($KUBECTL_PATH -n kube-system get ds aws-node -o jsonpath='{.spec.template.spec.containers[?(@.name=="aws-node")].image}')
    PREVIOUS_INIT_IMAGE=$($KUBECTL_PATH -n kube-system get ds aws-node -o jsonpath='{.spec.template.spec.initContainers[?(@.name=="aws-vpc-cni-init")].image}')
    echo "To restore the previous CNI images: $KUBECTL_PATH -n kube-system set image ds/aws-node aws-node=$PREVIOUS_CNI_IMAGE aws-vpc-cni-init=$PREVIOUS_INIT_IMAGE"
    $KUBECTL_PATH -n kube-system set image ds/aws-node aws-node="$IMAGE_NAME:$TEST_IMAGE_VERSION" aws-vpc-cni-init="$INIT_IMAGE_NAME:$TEST_IMAGE_VERSION"
    # The HyperPod tests run with subnet discovery disabled, so secondary ENIs are created in the node's subnet
    $KUBECTL_PATH -n kube-system set env ds/aws-node -c aws-node ENABLE_SUBNET_DISCOVERY=false
    if ! check_ds_rollout "aws-node" "kube-system" "20m"; then
        # Show why the new aws-node pods are not ready before the error handler deletes the cluster
        $KUBECTL_PATH -n kube-system get pods -l k8s-app=aws-node -o wide
        for pod in $($KUBECTL_PATH -n kube-system get pods -l k8s-app=aws-node --no-headers | awk '$2 != "2/2" {print $1}'); do
            $KUBECTL_PATH -n kube-system describe pod "$pod" | tail -20
            $KUBECTL_PATH -n kube-system logs "$pod" -c aws-node --tail=50 || true
        done
        false
    fi
else
    $KUBECTL_PATH apply -f "$TEST_CONFIG_PATH"
    check_ds_rollout "aws-node" "kube-system" "10m"
fi

CNI_IMAGE_UPDATE_DURATION=$((SECONDS - START))
echo "TIMELINE: Updating CNI image took $CNI_IMAGE_UPDATE_DURATION seconds."

TEST_PASS=0
if [[ $RUN_CNI_INTEGRATION_TESTS == true ]]; then
    echo "*******************************************************************************"
    echo "Running integration tests against current image"
    echo ""
    START=$SECONDS
    if [[ $RUN_HYPERPOD_TEST == true ]]; then
        echo "Running HyperPod ipamd tests with focus: $HYPERPOD_TEST_FOCUS"
        (cd "$INTEGRATION_TEST_DIR/ipamd" && CGO_ENABLED=0 ginkgo --focus="$HYPERPOD_TEST_FOCUS" -v --timeout 240m --grace-period="$GINKGO_GRACE_PERIOD" --no-color --fail-on-pending -- --cluster-kubeconfig="$KUBECONFIG" --cluster-name="$CLUSTER_NAME" --aws-region="$AWS_DEFAULT_REGION" --aws-vpc-id="$VPC_ID" --ng-name-label-key="$HYPERPOD_NG_LABEL_KEY" --ng-name-label-val="$HYPERPOD_NG_LABEL_VAL")
    else
        focus="CANARY"
        skip="STATIC_CANARY"
        echo "Running ginkgo tests with focus: $focus"
        (cd "$INTEGRATION_TEST_DIR/cni" && CGO_ENABLED=0 ginkgo --focus="$focus" --skip="$skip" -v --timeout 60m --grace-period="$GINKGO_GRACE_PERIOD" --no-color --fail-on-pending -- --cluster-kubeconfig="$KUBECONFIG" --cluster-name="$CLUSTER_NAME" --aws-region="$AWS_DEFAULT_REGION" --aws-vpc-id="$VPC_ID" --ng-name-label-key="kubernetes.io/os" --ng-name-label-val="linux")
        (cd "$INTEGRATION_TEST_DIR/ipamd" && CGO_ENABLED=0 ginkgo --focus="$focus" -v --timeout 60m --grace-period="$GINKGO_GRACE_PERIOD" --no-color --fail-on-pending -- --cluster-kubeconfig="$KUBECONFIG" --cluster-name="$CLUSTER_NAME" --aws-region="$AWS_DEFAULT_REGION" --aws-vpc-id="$VPC_ID" --ng-name-label-key="kubernetes.io/os" --ng-name-label-val="linux")
        (cd "$INTEGRATION_TEST_DIR/custom-networking-sgpp" && CGO_ENABLED=0 ginkgo -v --timeout 60m --grace-period="$GINKGO_GRACE_PERIOD" --no-color --fail-on-pending -- --cluster-kubeconfig="$KUBECONFIG" --cluster-name="$CLUSTER_NAME" --aws-region="$AWS_DEFAULT_REGION" --aws-vpc-id="$VPC_ID" --ng-name-label-key="kubernetes.io/os" --ng-name-label-val="linux")
    fi
    TEST_PASS=$?
    CURRENT_IMAGE_INTEGRATION_DURATION=$((SECONDS - START))
    echo "TIMELINE: Current image integration tests took $CURRENT_IMAGE_INTEGRATION_DURATION seconds."
    if [[ $TEST_PASS -eq 0 ]]; then
      emit_cloudwatch_metric "integration_test_status" "1"
    fi
fi

if [[ $TEST_PASS -eq 0 && "$RUN_CONFORMANCE" == true ]]; then
  echo "Running conformance tests against cluster."
  START=$SECONDS

  GOPATH=$(go env GOPATH)
  echo "PATH: $PATH"

  echo "Downloading kubernetes test from: https://dl.k8s.io/v$K8S_VERSION/kubernetes-test-linux-amd64.tar.gz"
  wget -qO- https://dl.k8s.io/v$K8S_VERSION/kubernetes-test-linux-amd64.tar.gz | tar -zxvf - --strip-components=3 -C ${TEST_BASE_DIR}  kubernetes/test/bin/e2e.test

  echo "Running e2e tests: "
  ${TEST_BASE_DIR}/e2e.test --ginkgo.focus="\[Serial\].*Conformance" --kubeconfig=$KUBECONFIG --ginkgo.fail-fast --ginkgo.no-color --ginkgo.flake-attempts 2 \
    --ginkgo.skip="(should support remote command execution over websockets)|(should support retrieving logs from the container over websockets)|\[Slow\]"

  CONFORMANCE_DURATION=$((SECONDS - START))
  emit_cloudwatch_metric "conformance_test_status" "1"
  echo "TIMELINE: Conformance tests took $CONFORMANCE_DURATION seconds."
fi

if [[ "$RUN_PERFORMANCE_TESTS" == true ]]; then
    echo "*******************************************************************************"
    echo "Running performance tests on current image"
    echo ""
    install_cw_agent
    wait_for_metrics_api
    START=$SECONDS
    run_performance_test 130
    run_performance_test 730
    run_performance_test 5000
    PERFORMANCE_DURATION=$((SECONDS - START))
    uninstall_cw_agent
fi

if [[ $RUN_KOPS_TEST == true ]]; then
    run_kops_conformance
fi

if [[ "$DEPROVISION" == true ]]; then
    START=$SECONDS

    deprovision_cluster

    if [[ "$RUN_BOTTLEROCKET_TEST" == true ]]; then
        emit_cloudwatch_metric "bottlerocket_test_status" "1"
    elif [[ "$RUN_PERFORMANCE_TESTS" == true ]]; then
        emit_cloudwatch_metric "performance_test_status" "1"
    fi

    DOWN_DURATION=$((SECONDS - START))
    echo "TIMELINE: Down processes took $DOWN_DURATION seconds."
    display_timelines
fi

if [[ $TEST_PASS -ne 0 ]]; then
    exit 1
fi
emit_cloudwatch_metric "error_occurred" "0"
