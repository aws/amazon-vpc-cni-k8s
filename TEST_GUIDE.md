# Test CNINode recovery in aws-node

Use this branch with an existing VPC Resource Controller (RC) or the
[controller review branch](https://github.com/Issacwww/amazon-vpc-resource-controller-k8s/tree/review/722-node-ownership).
The agent only patches its own active CNINode. The controller creates it.
No Node label, CNI version check or new RBAC permission is required.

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
