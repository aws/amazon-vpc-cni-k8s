# Test CNINode recovery in aws-node

Use this branch with an existing VPC Resource Controller (RC) or the
[controller review branch](https://github.com/Issacwww/amazon-vpc-resource-controller-k8s/tree/review/722-node-ownership).
The agent only patches its own active CNINode. The controller creates it.
No Node label, CNI version check or new RBAC permission is required.

## Full fix

These ranges include the code and tests from each upstream base through the
tested revision. The controller range includes PR #722 and all follow-up fixes.

| Component | Upstream base | Full diff |
| --- | --- | --- |
| VPC Resource Controller | `aws/main` | [`98710fbf...213257b5`](https://github.com/Issacwww/amazon-vpc-resource-controller-k8s/compare/98710fbf543cbcc642a9ce2830636858fc8f49c0...213257b5da109cb7311d905579b67ee154a6568b) |
| VPC CNI | `aws/master` | [`7fa551cd...ea85b94e`](https://github.com/Issacwww/amazon-vpc-cni-k8s/compare/7fa551cdf66e3f8dd680ddc61d979c69ba9b7141...ea85b94e9d5088dc7bcaaa5ddad9febabac95dc0) |

## Test setup

```bash
git clone --single-branch --branch review/722-cninode-features \
  https://github.com/Issacwww/amazon-vpc-cni-k8s.git cni-722
cd cni-722
git rev-parse HEAD
git diff --stat 7fa551cd...HEAD
```

## Local tests

Use the Go toolchain specified in `go.mod`. On Linux, run from this checkout.

```bash
CGO_ENABLED=0 go test -count=1 ./pkg/ipamd -run 'CNINode|TestInheritedSGP' -v
CGO_ENABLED=0 go test -count=1 ./pkg/ipamd
```

For a quick test of the Kubernetes patch logic on macOS or Linux, run

```bash
CGO_ENABLED=0 go test -count=1 pkg/ipamd/cninode.go pkg/ipamd/cninode_test.go
```

| Case | Expected result |
| --- | --- |
| Missing provider ID, prior instance or owner, terminating object or foreign manager | No write |
| Missing object or resource version conflict | Retry on a subsequent pass |
| Old object disappears after agent startup | Recover SGP on IPv4 and IPv6, including while IPv6 waits for the trunk |
| Custom networking enabled | Replace the old ENIConfig with the current node’s choice in the SGP patch |
| IPv4 at capacity without a trunk | No new SGP request. If SGP is already present, correct the inherited ENIConfig |
| Unrelated or reordered features | Preserve unrelated entries and avoid redundant writes |
| `ENABLE_POD_ENI=false` | Leave features untouched. This change does not detach a trunk |

## On a disposable EKS cluster

Follow the [controller test guide](https://github.com/Issacwww/amazon-vpc-resource-controller-k8s/blob/review/722-node-ownership/TEST_GUIDE.md)
for the three-spec runner, prerequisites and cleanup. Record the installed
controller and agent builds. Use the updated controller and agent for the
IPv6 leader change. Expect a working branch ENI with the same agent pod UID,
container ID and no restarts.

For an IPv4 node with custom networking, also compare the desired ENIConfig
with the actual EC2 subnet of a newly allocated branch interface. A corrected
CNINode alone cannot prove that an interface created earlier used the right subnet.
