# Changelog

## v1.23.4

* Bump the Network Policy Agent to `v1.6.0` ([#4012](https://github.com/aws/amazon-vpc-cni-k8s/pull/4012), @zac-nixon)
* Pack pod IPs into the fullest prefix so unused prefixes can be released ([#3923](https://github.com/aws/amazon-vpc-cni-k8s/pull/3923), @youwalther65)
* Report the `eks_insight` metric when a pod cannot be given an IP address ([#3982](https://github.com/aws/amazon-vpc-cni-k8s/pull/3982), @nakshah87)
* Add `nodeAgent.enableTcpResetOnDeny` to the Helm chart ([#3993](https://github.com/aws/amazon-vpc-cni-k8s/pull/3993), @aaithal)
* Accept `deny-only` in the Helm chart's `nodeAgent.enablePolicyEventLogs` to log DENY policy decisions only ([#3996](https://github.com/aws/amazon-vpc-cni-k8s/pull/3996), [#4017](https://github.com/aws/amazon-vpc-cni-k8s/pull/4017), @ishani-das)
* Publish the trunk ENI only after its link is configured ([#4000](https://github.com/aws/amazon-vpc-cni-k8s/pull/4000), @zac-nixon)
* Delete pod network policy state on every CNI DEL teardown path ([#3988](https://github.com/aws/amazon-vpc-cni-k8s/pull/3988), @david-newlin)
* Tolerate concurrent egress SNAT chain creation ([#3826](https://github.com/aws/amazon-vpc-cni-k8s/pull/3826), @Issacwww)
* Reclaim an unstamped host veth instead of failing the ADD ([#3991](https://github.com/aws/amazon-vpc-cni-k8s/pull/3991), @haouc)
* Stop listing every link when choosing the host veth MAC ([#3932](https://github.com/aws/amazon-vpc-cni-k8s/pull/3932), @iaroslav-reflection)
* JSON-escape env values when generating the CNI conflist ([#4003](https://github.com/aws/amazon-vpc-cni-k8s/pull/4003), @yash97)
* Start the InsufficientCidr cooldown when subnet discovery skips every ENI ([#3942](https://github.com/aws/amazon-vpc-cni-k8s/pull/3942), @casey-robertson-paypal)
* Set IPv6 `accept_redirects` to 0 on the host veth and VLAN link ([#3987](https://github.com/aws/amazon-vpc-cni-k8s/pull/3987), @Pavani-Panakanti)
* Skip ENIs whose EC2 attachment is detaching or detached ([#3913](https://github.com/aws/amazon-vpc-cni-k8s/pull/3913), @bcanvural)
* Fix the version label in the `awscni_build_info` metric ([#3879](https://github.com/aws/amazon-vpc-cni-k8s/pull/3879), @harbinresearcher)
* Wait for pods to be deleted before validating host networking teardown in tests ([#3999](https://github.com/aws/amazon-vpc-cni-k8s/pull/3999), @Pavani-Panakanti)
* Use AL2023 AMIs for the perf and SNAT test nodes ([#4019](https://github.com/aws/amazon-vpc-cni-k8s/pull/4019), @emilyhuaa)
* Bump the `aws-dependencies` group with 13 updates ([#4007](https://github.com/aws/amazon-vpc-cni-k8s/pull/4007))
* Bump the `k8s-dependencies` group with 5 updates ([#4006](https://github.com/aws/amazon-vpc-cni-k8s/pull/4006))
* Bump `github.com/prometheus/common` from 0.72.0 to 0.74.0 ([#4009](https://github.com/aws/amazon-vpc-cni-k8s/pull/4009))
* Bump `go.opentelemetry.io/otel/trace` from 1.45.0 to 1.47.0 ([#3984](https://github.com/aws/amazon-vpc-cni-k8s/pull/3984))

## v1.23.3

* Bump the Network Policy Agent to `v1.5.0` ([#3954](https://github.com/aws/amazon-vpc-cni-k8s/pull/3954), [#3966](https://github.com/aws/amazon-vpc-cni-k8s/pull/3966), @Issacwww)
* Validate the ENI IPv4 inventory against EC2 to drop stale IMDS entries ([#3908](https://github.com/aws/amazon-vpc-cni-k8s/pull/3908), @ishani-das)
* Preserve unrelated packet marks in the native nftables connmark restore ([#3875](https://github.com/aws/amazon-vpc-cni-k8s/pull/3875), @yash97)
* Avoid a transient connected route during ENI setup ([#3858](https://github.com/aws/amazon-vpc-cni-k8s/pull/3858), @MrTolerant)
* Handle the pod-not-found error in `DelNetwork` ([#3831](https://github.com/aws/amazon-vpc-cni-k8s/pull/3831), @Rajkaran-122)
* Account for the HyperPod reserved ENI slot when checking ENI capacity ([#3895](https://github.com/aws/amazon-vpc-cni-k8s/pull/3895), @AshwinS27)
* Call `SetupSignalHandler` only once for the kube client cache ([#3910](https://github.com/aws/amazon-vpc-cni-k8s/pull/3910), @Pitchfork-and-Torch)
* Validate host-veth ownership before reclaiming the name in routed-eni ([#3924](https://github.com/aws/amazon-vpc-cni-k8s/pull/3924), @haouc)
* Avoid building the ipamd-default logger in CNI plugins at `init()` ([#3929](https://github.com/aws/amazon-vpc-cni-k8s/pull/3929), @ishani-das)
* Add an optional `minReadySeconds` to the aws-node DaemonSet ([#3915](https://github.com/aws/amazon-vpc-cni-k8s/pull/3915), @nakshah87)
* Bump to Go 1.26.10 for CVE-2026-111943 ([#3940](https://github.com/aws/amazon-vpc-cni-k8s/pull/3940), @younsl)
* Unpin the Go patch version in `.go-version` ([#3939](https://github.com/aws/amazon-vpc-cni-k8s/pull/3939), @ishani-das)
* Update VPC IP resource limits ([#3936](https://github.com/aws/amazon-vpc-cni-k8s/pull/3936), @tzneal)
* Add trn3.48xlarge to the manual VPC IP limits ([#3897](https://github.com/aws/amazon-vpc-cni-k8s/pull/3897), @emilyhuaa)
* Replace `kubectl node-shell` with exec into a host-exec DaemonSet in tests ([#3907](https://github.com/aws/amazon-vpc-cni-k8s/pull/3907), @yash97)
* Guard the test agent metric-server connectivity metrics with a mutex to fix a data race ([#3957](https://github.com/aws/amazon-vpc-cni-k8s/pull/3957), @cdirubbio)
* Fix the add-on delete wait loop in tests exiting before the vpc-cni add-on is deleted ([#3956](https://github.com/aws/amazon-vpc-cni-k8s/pull/3956), @cdirubbio)
* Bound UDP traffic client reads and the job completion wait in tests to prevent hangs ([#3955](https://github.com/aws/amazon-vpc-cni-k8s/pull/3955), @cdirubbio)
* Fix integration test teardown leaks of subnets and security groups ([#3959](https://github.com/aws/amazon-vpc-cni-k8s/pull/3959), @cdirubbio)
* Add `--grace-period=10m` to ginkgo test runs so `AfterSuite` cleanup completes on timeout ([#3958](https://github.com/aws/amazon-vpc-cni-k8s/pull/3958), @cdirubbio)
* Wait 30s before sending traffic to Security Groups for Pods pods in tests ([#3963](https://github.com/aws/amazon-vpc-cni-k8s/pull/3963), @cdirubbio)
* Bump the test agent image to `aws-vpc-cni-test-helper:20261105` ([#3969](https://github.com/aws/amazon-vpc-cni-k8s/pull/3969), @cdirubbio)
* Fix the flaky cni-metrics-helper `addReqCount` assertion ([#3919](https://github.com/aws/amazon-vpc-cni-k8s/pull/3919), @nakshah87)
* Fix the traffic tester IPv6 metric URL ([#3905](https://github.com/aws/amazon-vpc-cni-k8s/pull/3905), @cdirubbio)
* Add `SKIP_ADDON_INSTALLATION` to the IPv6 integration test script ([#3928](https://github.com/aws/amazon-vpc-cni-k8s/pull/3928), @emilyhuaa)
* Bump `golang.org/x/net` from 0.60.0 to 0.62.0 for CVE-2026-78661 and CVE-2026-97045 ([#3964](https://github.com/aws/amazon-vpc-cni-k8s/pull/3964), @Issacwww)
* Bump the `aws-dependencies` group with 13 updates ([#3901](https://github.com/aws/amazon-vpc-cni-k8s/pull/3901)) and 12 updates ([#3948](https://github.com/aws/amazon-vpc-cni-k8s/pull/3948))
* Bump the `k8s-dependencies` group with 5 updates ([#3900](https://github.com/aws/amazon-vpc-cni-k8s/pull/3900))
* Bump the `other-deps` group with 3 updates ([#3889](https://github.com/aws/amazon-vpc-cni-k8s/pull/3889))
* Bump `google.golang.org/grpc` from 1.83.2 to 1.85.0 ([#3949](https://github.com/aws/amazon-vpc-cni-k8s/pull/3949))
* Bump `github.com/containernetworking/cni` from 1.3.0 to 1.3.1 ([#3903](https://github.com/aws/amazon-vpc-cni-k8s/pull/3903))
* Bump `github.com/prometheus/client_golang` from 1.24.0 to 1.25.0 ([#3950](https://github.com/aws/amazon-vpc-cni-k8s/pull/3950))
* Bump `github.com/onsi/ginkgo/v2` from 2.32.0 to 2.33.1 ([#3902](https://github.com/aws/amazon-vpc-cni-k8s/pull/3902))
* Bump `github.com/onsi/gomega` from 1.42.1 to 1.44.0 ([#3951](https://github.com/aws/amazon-vpc-cni-k8s/pull/3951))
* Bump `golang.org/x/sys` from 0.48.0 to 0.49.0 ([#3904](https://github.com/aws/amazon-vpc-cni-k8s/pull/3904))
* Bump `aws-actions/configure-aws-credentials` from 6.2.4 to 6.3.0 ([#3890](https://github.com/aws/amazon-vpc-cni-k8s/pull/3890))
* Bump `github.com/aws/amazon-vpc-cni-k8s` in `/test/agent` from 1.22.4 to 1.23.2 ([#3848](https://github.com/aws/amazon-vpc-cni-k8s/pull/3848))

## v1.23.2

* Self-heal the IPv6 datastore and harden EC2 client retry behavior ([#3873](https://github.com/aws/amazon-vpc-cni-k8s/pull/3873), @emilyhuaa)
* Reject invalid VLAN IDs in routed-eni, validating before veth creation ([#3854](https://github.com/aws/amazon-vpc-cni-k8s/pull/3854), @zac-nixon)
* Fail open when the `DescribeSubnets` call for ENI subnet discovery fails ([#3843](https://github.com/aws/amazon-vpc-cni-k8s/pull/3843), @cdirubbio)
* Use the `sagemaker:AttachClusterNodeNetworkInterface` API for HyperPod nodes ([#3874](https://github.com/aws/amazon-vpc-cni-k8s/pull/3874), @AshwinS27)
* Bump to Go 1.26.6 ([#3865](https://github.com/aws/amazon-vpc-cni-k8s/pull/3865), @zac-nixon)
* Fix flaky SNAT test ([#3869](https://github.com/aws/amazon-vpc-cni-k8s/pull/3869), @zac-nixon)
* Bump the curl image version used in tests ([#3881](https://github.com/aws/amazon-vpc-cni-k8s/pull/3881), @cdirubbio)
* Update the Nginx test image to 1.31.5-alpine-slim ([#3883](https://github.com/aws/amazon-vpc-cni-k8s/pull/3883), @cdirubbio)
* Update perf-cluster AMI family to AmazonLinux2023 ([#3884](https://github.com/aws/amazon-vpc-cni-k8s/pull/3884), @cdirubbio)
* Bump the `aws-dependencies` group with 11 updates (aws-sdk-go-v2 services, smithy-go) ([#3850](https://github.com/aws/amazon-vpc-cni-k8s/pull/3850))
* Bump the `k8s-dependencies` group with 4 updates ([#3866](https://github.com/aws/amazon-vpc-cni-k8s/pull/3866))
* Bump the `other-deps` group with 2 updates (`docker/setup-qemu-action`, `docker/setup-buildx-action`) ([#3870](https://github.com/aws/amazon-vpc-cni-k8s/pull/3870))
* Bump `google.golang.org/grpc` from 1.83.1 to 1.83.2 ([#3867](https://github.com/aws/amazon-vpc-cni-k8s/pull/3867))
* Bump `github.com/containernetworking/plugins` from 1.9.0 to 1.9.1 ([#3851](https://github.com/aws/amazon-vpc-cni-k8s/pull/3851))
* Bump `google.golang.org/protobuf` to 1.36.12 ([#3853](https://github.com/aws/amazon-vpc-cni-k8s/pull/3853))
* Bump `helm.sh/helm/v4` from 4.2.2 to 4.3.0 ([#3852](https://github.com/aws/amazon-vpc-cni-k8s/pull/3852))
* Bump `aws-actions/configure-aws-credentials` from 6.2.3 to 6.2.4 ([#3860](https://github.com/aws/amazon-vpc-cni-k8s/pull/3860))

## v1.23.1

* Serve node IP and instance ID to the Network Policy Agent via gRPC — the agent now sources `NodeIPv4`, `NodeIPv6`, and `InstanceID` from ipamd instead of querying IMDS ([#3827](https://github.com/aws/amazon-vpc-cni-k8s/pull/3827), @viveksb007)
* Add `Region` to `NetworkPolicyAgentConfigReply` so the agent can resolve its region without calling IMDS ([#3829](https://github.com/aws/amazon-vpc-cni-k8s/pull/3829), @viveksb007)
* Update VPC IP resource limits ([#3801](https://github.com/aws/amazon-vpc-cni-k8s/pull/3801))
* Don't fail on IPv6-only unmanaged ENIs in an IPv4 cluster (handled via `getENIMetadata`) ([#3681](https://github.com/aws/amazon-vpc-cni-k8s/pull/3681), @cdirubbio)
* Clean up the `primaryIP` map entry when an ENI is freed in `tryFreeENI` ([#3727](https://github.com/aws/amazon-vpc-cni-k8s/pull/3727))
* Helm: render `podMonitor.scrapeTimeout` in the PodMonitor template ([#3804](https://github.com/aws/amazon-vpc-cni-k8s/pull/3804), @OdaloV)
* Pin busybox and curl images used in tests ([#3820](https://github.com/aws/amazon-vpc-cni-k8s/pull/3820))
* Bump `github.com/go-logr/logr` from 1.4.3 to 1.4.4 ([#3817](https://github.com/aws/amazon-vpc-cni-k8s/pull/3817))
* Bump the `aws-dependencies` group with 11 updates (aws-sdk-go-v2 services, vpc-resource-controller, smithy-go) ([#3815](https://github.com/aws/amazon-vpc-cni-k8s/pull/3815))
* Bump `github.com/apparentlymart/go-cidr` from 1.1.0 to 1.1.1 ([#3816](https://github.com/aws/amazon-vpc-cni-k8s/pull/3816))
* Bump `oras.land/oras-go/v2` from 2.6.1 to 2.6.2 ([#3828](https://github.com/aws/amazon-vpc-cni-k8s/pull/3828))
* Bump `github.com/aws/amazon-vpc-cni-k8s` (test/agent) from 1.22.3 to 1.22.4 ([#3814](https://github.com/aws/amazon-vpc-cni-k8s/pull/3814))
* Bump `actions/stale` from 10.4.0 to 11.0.0 ([#3812](https://github.com/aws/amazon-vpc-cni-k8s/pull/3812))
* Bump `aws-actions/configure-aws-credentials` from 6.2.2 to 6.2.3 ([#3794](https://github.com/aws/amazon-vpc-cni-k8s/pull/3794))

## v1.23.0

> [!WARNING]
> This release must be run with Network Policy Agent `v1.4.1`. #3739 moves the IPAMD gRPC server from a TCP port to a Unix domain socket, so the Network Policy Agent must be on `v1.4.1` to connect over the socket.

* chore: deps bump for CVE fix by @viveksb007 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3689
* chore: bump containernetworking/plugins FETCH_VERSION to v1.9.0 by @nakshah87 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3687
* Adding CNI v1.21.2 release by @haouc in https://github.com/aws/amazon-vpc-cni-k8s/pull/3690
* Add ec2:DescribeSecurityGroups to IAM policy by @johanneswuerbach in https://github.com/aws/amazon-vpc-cni-k8s/pull/3709
* Add prerouting connmark rules through nftable instead of iptables. by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3588
* Mixed os snat weekly cron by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3707
* pkg/ipamd: fix dropped test error by @alrs in https://github.com/aws/amazon-vpc-cni-k8s/pull/3622
* Fix unmanaged eni by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3660
* Latest nginx by @Issacwww in https://github.com/aws/amazon-vpc-cni-k8s/pull/3733
* chore: update VPC IP resource limits by @github-actions[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3673
* build(deps): bump actions/checkout from 6.0.2 to 6.0.3 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3718
* build(deps): bump docker/setup-qemu-action from 3.6.0 to 4.1.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3715
* build(deps): bump golang.org/x/sys from 0.41.0 to 0.45.0 in /test/agent by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3714
* build(deps): bump actions/dependency-review-action from 4.9.0 to 5.0.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3679
* build(deps): bump actions/stale from 10.2.0 to 10.3.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3701
* build(deps): bump docker/setup-buildx-action from 4.0.0 to 4.1.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3700
* build(deps): bump github.com/onsi/ginkgo/v2 from 2.25.1 to 2.32.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3641
* chore: cleanup dead code from esgd revert by @cdirubbio in https://github.com/aws/amazon-vpc-cni-k8s/pull/3728
* test/eni-subnet-discovery: size replicas by instance ENI capacity and harden cleanup by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3742
* build(deps): bump github.com/samber/lo from 1.51.0 to 1.53.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3750
* build(deps): bump go.uber.org/zap from 1.27.1 to 1.28.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3751
* build(deps): bump golang.org/x/sys from 0.45.0 to 0.46.0 in /test/agent by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3749
* fix: resolve ci account vpc leaking during ITs by @cdirubbio in https://github.com/aws/amazon-vpc-cni-k8s/pull/3755
* tests: update eksctl for CI to not use default addon PDBs by @cdirubbio in https://github.com/aws/amazon-vpc-cni-k8s/pull/3757
* Move gRPC server to Unix socket and scrub introspection data by @oliviassss in https://github.com/aws/amazon-vpc-cni-k8s/pull/3739
* build(deps): bump docker/setup-buildx-action from 4.1.0 to 4.2.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3760
* build(deps): bump docker/setup-qemu-action from 4.1.0 to 4.2.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3761
* build(deps): bump actions/checkout from 6.0.3 to 7.0.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3745
* Group github action dependency updates together by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3766
* build(deps): bump golang.org/x/net from 0.55.0 to 0.57.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3771
* test/eni-subnet-discovery: bound subnet teardown to 5m poll and fail loud on leak by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3773
* test: fix custom-networking BeforeSuite ASG scale-to-0 wait by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3775
* Fix misleading duration format in DAD-wait timeout error message by @viveksb007 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3776
* build(deps): bump the other-deps group with 2 updates by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3772
* build(deps): bump the aws-dependencies group across 1 directory with 11 updates by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3648
* build(deps): bump golang.org/x/sys from 0.46.0 to 0.47.0 in /test/agent by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3767
* build(deps): bump github.com/onsi/gomega from 1.40.0 to 1.42.1 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3769
* build(deps): bump github.com/prometheus/common from 0.67.5 to 0.69.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3770
* chore: update VPC IP resource limits by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3778
* build(deps): bump aws-actions/configure-aws-credentials from 5579c002bb4778aa43395ef1df492868a9a1c83f to e3dd6a429d7300a6a4c196c26e071d42e0343502 in the aws-deps group across 1 directory by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3768
* build(deps): bump github.com/aws/amazon-vpc-cni-k8s from 1.20.4 to 1.22.3 in /test/agent in the aws-dependencies group across 1 directory by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3748
* build(deps): bump aws-actions/configure-aws-credentials from 4.0.2 to 6.2.2 in the aws-deps group by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3783
* build(deps): bump the other-deps group with 3 updates by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3784
* test: pin nginx image to 1.31.2 (nginx:latest tag does not exist) by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3786
* test: fix custom-networking/SGPP integration failures and teardown VPC leak by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3787
* chore: update VPC IP resource limits by @github-actions[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3790

## v1.22.2

* Reverting Security Group Discovery feature in https://github.com/aws/amazon-vpc-cni-k8s/pull/3720

## v1.22.1

* feat: Enhanced subnet discovery - allow customers to exclude specific subnets from pod allocation by tagging with `kubernetes.io/role/cni=0` and include subnets with `kubernetes.io/role/cni=1`
* feat: Custom security groups for pods on secondary ENIs - tag security groups with `kubernetes.io/role/cni=1` to apply them to ENIs in discovered subnets
* feat: Cluster-specific subnet filtering using `cni.networking.k8s.aws/cluster/<cluster-name>` tag for multi-cluster VPC environments
* feat: Primary ENI subnet exclusion - when primary subnet is tagged with `cni=0`, new ENIs are created only in secondary subnets

## v1.21.2

* Bug fixes and improvements
* Bump Network Policy Agent to v1.3.5 - Removing CPE CRD checks as the CRD should be installed by default

## v1.21.1

* Bug fix for Network Policy Agent

## v1.21.0

* chore: update VPC IP resource limits by @github-actions[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3521
* Bump peter-evans/create-pull-request from 7.0.5 to 7.0.9 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3519
* Bump golang.org/x/crypto from 0.40.0 to 0.45.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3515
* Merge into release branch  by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3522
* updating changelog by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3525
* chore: update VPC IP resource limits by @github-actions[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3532
* updating setup go fo gh action by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3537
* update tags by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3535
* update golang version by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3536

## v1.20.5

* enabling pod egress traffic test for under mac address policy variation by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3459
* Bump the aws-dependencies group with 9 updates by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3465
* chore: update VPC IP resource limits by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3476
* bumping kops tag to v1.34 by @Supreeth095 in https://github.com/aws/amazon-vpc-cni-k8s/issues/3477
* feat: add retry logic for netlink dump operations by @dcoppa in https://github.com/aws/amazon-vpc-cni-k8s/pull/3440
* chore: update VPC IP resource limits by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3481
* Updating network policy agent version by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3491
* Bump actions/dependency-review-action from 4.3.3 to 4.8.1 by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3485
* Bump actions/setup-go from 5.5.0 to 6.0.0 by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3486
* Gracefully handle v4 (unmanaged) ENIs on IPv6 node by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3489
* Go bump by @Supreeth095 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3500
* chore: update VPC IP resource limits by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3502
* nit: Update README to separate ENI Tags from Subnet Tags by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3508
* Update NP agent version for release by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3492
* Updating CNI cn yaml file by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/
* Bumping up containerd version for CVE fix by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3512
* chore: update VPC IP resource limits by @github-actions[bot] and @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3514

## v1.20.4

* Updating SNAT variable documentation by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3439
* Bump the k8s-dependencies group with 5 updates by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3426
* Bump the aws-dependencies group with 11 updates by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3424
* Optimize ENI slot reservation for non-supported instance type by @phuhung273 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3250
* Include all plugins for Multus by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3470
* fix: format string bug in GetPodMTU error logging by @dcoppa in https://github.com/aws/amazon-vpc-cni-k8s/pull/3471

## v1.20.3

* chore: update VPC IP resource limits by @github-actions[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3441
* chore: update VPC IP resource limits by @github-actions[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3453
* Optionally setting up Route table for non zero Network Cards if AMI is already configuring at bootup by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3452
* Add overrideRepository images option by @QuentinBtd in https://github.com/aws/amazon-vpc-cni-k8s/pull/3435
* Initialize controller-runtime logger by @dcoppa in https://github.com/aws/amazon-vpc-cni-k8s/pull/3443

## v1.20.2
* Bump github.com/samber/lo from 1.49.1 to 1.51.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3386
* Bump github.com/prometheus/client_model from 0.6.1 to 0.6.2 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3385
* Bump the aws-dependencies group with 11 updates by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3384
* Adding release notes and chart update by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3399
* updating tags by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3400
* Add and configure soak tests workflow by @Supreeth095 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3404
* Add and configure soak tests workflow by @Supreeth095 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3407
* Bump actions/checkout from 4.1.7 to 5.0.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3409
* Bump helm.sh/helm/v3 from 3.18.4 to 3.18.5 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3401
* Removing pinning of golang version by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3411
* Bump the k8s-dependencies group across 1 directory with 5 updates by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3413
* chore: update VPC IP resource limits by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3419
* chore: update VPC IP resource limits by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3420
* Fetch only necessary plugins by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3416
* chore: update VPC IP resource limits by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3422
* chore: update VPC IP resource limits by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3438
* Move npagent server port to unix socket by @Pavani-Panakanti in https://github.com/aws/amazon-vpc-cni-k8s/pull/3442

## v1.20.1
* Adding release notes for mult-nic feature by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3350
* bumping kops tag by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3355
* updating kops tag in workflow by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3356
* bumping kops tag to v1.33.0-beta.1 by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3357
* adding github action monitoring in dependabot by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3360
* Bump actions/setup-go from 5.0.1 to 5.5.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3365
* Bump docker/setup-buildx-action from 3.3.0 to 3.11.1 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3362
* adding manual run option to integration test workflow by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3369
* Bump google.golang.org/protobuf from 1.36.5 to 1.36.6 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3367
* Bump the aws-dependencies group with 3 updates by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3366
* updated README.md by @viveksb007 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3371
* Bump docker/setup-qemu-action from 3.0.0 to 3.6.0 by @dependabot[bot] in https://github.com/aws/amazon-vpc-cni-k8s/pull/3373
* bypassing udev interference by assigning mac address to host side veth by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3354
* Updating static config for instances and better error handling by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3378
* fixing codecoverage report issue by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3382
* Merge from master to release-1.20 by @jaydeokar in https://github.com/aws/amazon-vpc-cni-k8s/pull/3376


## v1.20.0
* Feature - Adding support in CNI for managing multiple network interface card on the instance in #3347,#3349
* Dependency - Bump helm.sh/helm/v3 from 3.18.1 to 3.18.4 in #3346
* Dependency - Bump aws-dependencies in #3337
* Improvement - Build CNI plugins from source in #3343
* Fix - Fix error when Network policy agent GRPC call fails in #3320
* Fix - Fix race condition when force deleting pod using a security group for pod feature in #3304
* Improvement - Add latency metrics for ipamd init in #3301

## v1.19.6
* Dependency - Bump k8s.io/apimachinery from 0.32.3 to 0.33.0 by @dependabot in #3279
* Dependency - Bump golang.org/x/sys from 0.31.0 to 0.32.0 in /test/agent in #3280
* Fix - fixed integration test script by @viveksb007 in #3282 
* Fix - Adding CVE fixes and remove pinned dependencies by @jaydeokar  in #3283
* Dependency - Updating netlink to v1.3.1 by @jaydeokar in #3286
* Feature - adding ENABLE_IMDS_ONLY_MODE configuration so ipamd will not interact with EC2 for node init and reconcile by @bhaoz in #3287

## v1.19.5
* Fix - fixed node init failure when using custom networking and SGPP @oliviassss in #3277

## v1.19.4
* Improvement - Update AWS VPC CNI to SDK V2 Update - master branch by @orsenthil in #3070 
* Fix - Handle EKS Service for the Beta Endpoint by @orsenthil in #3143
* Manifest - Adding multus v4.1.4 manifest by @jaydeokar in #3154 
* Tests - KOps Integration Test Follow Up by @dshehbaj in #3149
* Fix - fix(test): add volume mount for docker-func-test target by @omerap12 in #3160
* Fix - cni-metrics-helper metrics: do type assertion before type casting by @dshehbaj in #3152
* Improvement - Add CNINode to cache filter by @dims in #3164
* Fix - remove null creationTimestamp from CRD metadata by @omerap12 in #3163
* Fix - issue with primary ENI ip lookup when an ENI has both IPv4 and IPv6 Address Assigned by @orsenthil in #3156
* Improvement - Use awshttp client instead of smithy httpclient by @orsenthil in #3193
* Fix - retryOnConflict shouldnt' retry on NotFound by @haouc in #3192
* Improvement - Update awsutils.go by @git4example in #3191
* Improvement - Add grpc call to fetch networkpolicymode from NP by @Pavani-Panakanti in #3202
* Improvement - Changes to attach probes at pod start by @haouc in #3206
* Improvement - adding eni owner tag if cluster name is present by @yash97 #3228
* Improvement - only cache CNINode when SGP is in use by @oliviassss #3242
* Improvement - Remove dependency on apiserver for IPAMD startup by @oliviassss #3243
* Fix - Skip configuring NP related if network_policy_enforcing_mode is not set by @Pavani-Panakanti #3254
* Doc and charts update

## v1.19.3

* Improvement - Changes to attach probes at pod start by @pavanipt and @haouc in https://github.com/aws/amazon-vpc-cni-k8s/pull/3206
* Improvement - Add grpc call to fetch networkpolicymode from NP by @pavanipt in https://github.com/aws/amazon-vpc-cni-k8s/pull/3202
* Update NP agent to v1.2.0 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3209


## v1.19.2

* Feature: run make generate-limits to update the max pods file by @tzneal in https://github.com/aws/amazon-vpc-cni-k8s/pull/3141
* Tests: Fix KOps Integration Test by @dshehbaj in https://github.com/aws/amazon-vpc-cni-k8s/pull/3140
* Bug-Fix:  Revert "utils prometheusmetrics: convert gauges to counters (#3093)" by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/3147
* Docs: Update NP strict mode doc by @Pavani-Panakanti in https://github.com/aws/amazon-vpc-cni-k8s/pull/3125
* Docs: adding email to share node bundle by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3134
* Dependency: crypto module dependency https://github.com/aws/amazon-vpc-cni-k8s/pull/3151
* Dependency: Dependabot PRs.  https://github.com/aws/amazon-vpc-cni-k8s/pull/3135
* Dependency: Dependabot PRs.  https://github.com/aws/amazon-vpc-cni-k8s/pull/3137
* Dependency:  Bump golang.org/x/sys from 0.27.0 to 0.28.0 in /test/agent by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/3138
 
## v1.19.1

* Skipped
 
## v1.19.0

* Manifest update for unsupported compute type

## v1.18.6

### What's Changed

* Improvement -  Add byobject filter on nodes #2888
* Improvement -  Move KUBE_CONFIG_PATH variable to KUBECONFIG variable #3015
* Improvement -  Update Limits and Add New Instance Types. #3077

* Dependency -  Bump google.golang.org/grpc from 1.62.0 to 1.67.1 #3056
* Dependency -  Bump github.com/prometheus/common from 0.53.0 to 0.60.0 #3057
* Dependency -  Bump golang.org/x/sys from 0.24.0 to 0.25.0 in /test/agent #3052
* Dependency -  update upstream cni to 1.5.1 #3065
* Dependency -  Bump k8s.io/client-go from 0.30.3 to 0.31.1 #3036
* Dependency -  Bump github.com/vishvananda/netlink from 1.2.1-beta.2 to 1.3.0 #3054
* Docs  -  Document the limitation of SGP with kube-proxy IPVS mode. #3064
* Bugfix - https://github.com/aws/amazon-vpc-cni-k8s/pull/3088
* Bugfix -  Fix the SCRIPT_DIR reference in integration tests. #3090

## v1.18.5

## What's Changed

* Improvement - Filter out interfaces with no ip info by @Pavani-Panakanti in https://github.com/aws/amazon-vpc-cni-k8s/pull/3047 

## New Contributors
* @Pavani-Panakanti made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/3047

## v1.18.4

## What's Changed

* Dependency - Bump golang.org/x/sys from 0.21.0 to 0.22.0 in https://github.com/aws/amazon-vpc-cni-k8s/pull/3005
* Dependency - Bump github.com/onsi/gomega from 1.33.1 to 1.34.1 https://github.com/aws/amazon-vpc-cni-k8s/pull/3002
* Dependency - Bump github.com/aws/aws-sdk-go from 1.54.11 to 1.55.5 https://github.com/aws/amazon-vpc-cni-k8s/pull/3000
* Dependency - Bump github.com/onsi/ginkgo/v2 from 2.19.0 to 2.19.1 https://github.com/aws/amazon-vpc-cni-k8s/pull/3001
* Dependency - Bump k8s.io/client-go from 0.30.2 to 0.30.3 https://github.com/aws/amazon-vpc-cni-k8s/pull/3003
* Dependency - Bump github.com/containernetworking/cni from 1.2.0 to 1.2.3 https://github.com/aws/amazon-vpc-cni-k8s/pull/3004
* Bugfix     - fix: init.image.pullPolicy and nodeAgent.image.pullPolicy not being respect https://github.com/aws/amazon-vpc-cni-k8s/pull/3010
* Dependency - Bump github.com/docker/docker https://github.com/aws/amazon-vpc-cni-k8s/pull/3011
* Bugfix     - Bug fix: Ensure exact IP match between IMDS and local datastore. https://github.com/aws/amazon-vpc-cni-k8s/pull/3033
* Dependency - Bump github.com/prometheus/client_model from 0.6.0 to 0.6.1 https://github.com/aws/amazon-vpc-cni-k8s/pull/3024
* Dependency - Bump github.com/coreos/go-iptables from 0.7.0 to 0.8.0 https://github.com/aws/amazon-vpc-cni-k8s/pull/3020
* Dependency - Bump golang.org/x/sys from 0.22.0 to 0.25.0 https://github.com/aws/amazon-vpc-cni-k8s/pull/3037
* Dependency - Bump google.golang.org/protobuf from 1.34.1 to 1.34.2 https://github.com/aws/amazon-vpc-cni-k8s/pull/3023

## v1.18.3

## What's Changed

* Feature - [cni-metrics-helper] Expose container port when enabling prometheus metrics by @toVersus in https://github.com/aws/amazon-vpc-cni-k8s/pull/2957
* Feature - Add extraEnv for add additional env from configmap or secrets to aws-node daemonset by @gawsoftpl in https://github.com/aws/amazon-vpc-cni-k8s/pull/2946
* Feature - Upgrade to latest versions of GitHub actions by @electrocucaracha in https://github.com/aws/amazon-vpc-cni-k8s/pull/2952
* Feature - use __MTU__ variable for IPv4 egress-cni too by @benben in https://github.com/aws/amazon-vpc-cni-k8s/pull/2951

* Bugfix - Subnet Discovery - Unfilled ENI fix by @jchen6585 in https://github.com/aws/amazon-vpc-cni-k8s/pull/2954
* Bugfix - Update the APISpec Schema definition for ENIConfig. by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2969
* Bugfix - Use ECR Mirror for Curl Test Image. by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2956
* Bugfix - Add unit test and readme update for POD_MTU/ AWS_VPC_ENI_MTU for Egress plugin behavior. by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2979
* Bugfix - bugfix: templating broken on helm when cniconfig is enabled by @FatPudgeB93 in https://github.com/aws/amazon-vpc-cni-k8s/pull/2983
* Bugfix - Update vpc_ip_resource_limit.go link in README.md by @kimsehwan96 in https://github.com/aws/amazon-vpc-cni-k8s/pull/2986
* Bugfix - updating iam doc with subnet policy by @yash97 in https://github.com/aws/amazon-vpc-cni-k8s/pull/2992

* Cleanup - Skip Static Canary in run-integration-test in Github. by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2935
* Cleanup - Helpful Make target to login to public ECR. by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2934
* Cleanup - Run Kops Test Separately to triage failures. by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2936
* Cleanup - Update test options default value and help. by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2955
* Cleanup - Refactor static canary tests. by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2966

* Dependency - Update golang to go1.22.3 by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2924
* Dependency - Bump go.uber.org/zap from 1.26.0 to 1.27.0 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2938
* Dependency - Bump golang.org/x/sys from 0.19.0 to 0.20.0 in /test/agent by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2937
* Dependency - Update .go-version to 1.22.4 by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2950
* Dependency - Bump github.com/containernetworking/cni from 1.1.2 to 1.2.0 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2901
* Dependency - Bump sigs.k8s.io/controller-runtime from 0.17.0 to 0.18.4 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2962
* Dependency - Bump k8s.io/cli-runtime from 0.29.0 to 0.30.2 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2965
* Dependency - Bump helm.sh/helm/v3 from 3.14.3 to 3.15.2 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2964
* Dependency - Bump github.com/aws/aws-sdk-go from 1.51.32 to 1.54.11 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2976
* Dependency - Bump github.com/go-logr/logr from 1.4.1 to 1.4.2 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2975
* Dependency - Bump github.com/prometheus/client_golang from 1.19.0 to 1.19.1 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2972
* Dependency - Bump golang.org/x/sys from 0.20.0 to 0.21.0 in /test/agent by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2977
* Dependency - Bump github.com/containernetworking/plugins from 1.4.1 to 1.5.1 by @dependabot in https://github.com/aws/amazon-vpc-cni-k8s/pull/2974
* Dependency - chore: Update .go-version by @orsenthil in https://github.com/aws/amazon-vpc-cni-k8s/pull/2981

## New Contributors
* @toVersus made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2957
* @electrocucaracha made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2952
* @benben made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2951
* @gawsoftpl made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2946
* @FatPudgeB93 made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2983
* @kimsehwan96 made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2986
* @yash97 made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2992

**Full Changelog**: https://github.com/aws/amazon-vpc-cni-k8s/compare/v1.18.2...v1.18.3


## v1.18.2

* Enhancement - [Improve "cni-metrics-helper" setup experience](https://github.com/aws/amazon-vpc-cni-k8s/pull/2874) (@guessi)
* Enhancement - [Filter Managed ENI.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2895) (@orsenthil)
* Enhancement - [Soak Test for CNI.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2915) (@orsenthil)
* Enhancement - [Switch to counter type metic for awscni_no_available_ip_addresses](https://github.com/aws/amazon-vpc-cni-k8s/pull/2919) (@liptanbiswas)
* Enhancement - [Expose network policy log file location to be configured using helm](https://github.com/aws/amazon-vpc-cni-k8s/pull/2925) (@orsenthil)

* Bugfix      - [Add correct labels to CNI metrics chart.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2889) (@orsenthil)
* Bugfix      - [Skip Soak Test while running other tests.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2922) (@orsenthil)

* Cleanup    - [remove unused Dockerfile](https://github.com/aws/amazon-vpc-cni-k8s/pull/2869) (@sushrk)
* Cleanup    - [CHANGELOG, chart, and manifest changes following VPC CNI v1.18.0 release](https://github.com/aws/amazon-vpc-cni-k8s/pull/2876) (@jchen6585)
* Cleanup    - [Fix merge conflicts from release-1.18 to master](https://github.com/aws/amazon-vpc-cni-k8s/pull/2881) (@jchen6585)
* Cleanup     - [Added information on the build troubleshooting.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2890) (@orsenthil)
* Cleanup     - [Remove unused code in vpc cni init and vpc cni binary](https://github.com/aws/amazon-vpc-cni-k8s/pull/2891) (@orsenthil)
* Cleanup     - [Merge release-1.18 to master after v1.18.1 release](https://github.com/aws/amazon-vpc-cni-k8s/pull/2914) (@jchen6585)

* Dependency - [Bump github.com/onsi/ginkgo/v2 from 2.14.0 to 2.17.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/2864) (@dependabot)
* Dependency - [Bump github.com/stretchr/testify from 1.8.4 to 1.9.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2863) (@dependabot)
* Dependency-  [Bump github.com/prometheus/common from 0.48.0 to 0.52.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/2866) (@dependabot)i
* Dependency - [Bump helm.sh/helm/v3 from 3.14.2 to 3.14.3](https://github.com/aws/amazon-vpc-cni-k8s/pull/2862) (@dependabot)
* Dependency - [Bump golang.org/x/sys from 0.17.0 to 0.18.0 in /test/agent](https://github.com/aws/amazon-vpc-cni-k8s/pull/2859) (@dependabot)
* Dependency - [Bump github.com/containernetworking/plugins from 1.4.0 to 1.4.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/2860)  (@dependabot)
* Dependency - [Update Kops test for 1.30](https://github.com/aws/amazon-vpc-cni-k8s/pull/2868) (@jchen6585)
* Dependency - [Update .go-version to 1.22.2 to fix CVE reports](https://github.com/aws/amazon-vpc-cni-k8s/pull/2870) (@orsenthil)
* Dependency  - [Bump golang.org/x/sys from 0.18.0 to 0.19.0 in /test/agent](https://github.com/aws/amazon-vpc-cni-k8s/pull/2898) (@dependabot)
* Dependency  - [Update .go-version to fix GO-2024-2824](https://github.com/aws/amazon-vpc-cni-k8s/pull/2911) (@orsenthil)
* Dependency  - [Bump github.com/aws/amazon-vpc-resource-controller-k8s from 1.4.1 to 1.5.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2910) (@dependabot)
* Dependency  - [Update ENI Limits.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2920) (@orsenthil)
* Dependency  - [Update golang to go1.22.3](https://github.com/aws/amazon-vpc-cni-k8s/pull/2924) (@orsenthil)
* Dependency  - [Bump k8s.io/api from 0.29.3 to 0.30.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/2918) (@dependabot)


**New Contributors**

* @kwohlfahrt made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2841
* @guessi made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2874
* @liptanbiswas made their first contribution in https://github.com/aws/amazon-vpc-cni-k8s/pull/2919

## v1.18.1

* Bug - [Mount /run/xtables.lock as FileOrCreate in Helm chart](https://github.com/aws/amazon-vpc-cni-k8s/pull/2841) (@kwohlfahrt)
* Enhancement - [Update .go-version to 1.22.2 to fix CVE reports.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2870) (@orsenthil)
* Cleanup - [remove unused Dockerfile](https://github.com/aws/amazon-vpc-cni-k8s/pull/2869) (@sushrk)
* Dependency - [Bump github.com/containernetworking/plugins from 1.4.0 to 1.4.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/2860) (@dependabot)
* Dependency - [Bump golang.org/x/sys from 0.17.0 to 0.18.0 in /test/agent](https://github.com/aws/amazon-vpc-cni-k8s/pull/2859) (@dependabot)
* Dependency - [Bump helm.sh/helm/v3 from 3.14.2 to 3.14.3](https://github.com/aws/amazon-vpc-cni-k8s/pull/2862) (@dependabot)
* Dependency - [Bump github.com/prometheus/common from 0.48.0 to 0.52.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/2866) (@dependabot)
* Dependency - [Bump github.com/stretchr/testify from 1.8.4 to 1.9.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2863) (@dependabot)
* Dependency - [Bump github.com/onsi/ginkgo/v2 from 2.14.0 to 2.17.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/2864) (@dependabot)

## v1.18.0

* Cleanup - [run make generate-limits](https://github.com/aws/amazon-vpc-cni-k8s/pull/2835) (@jaydeokar)
* Dependency - [Bump github.com/docker/docker from 24.0.7+incompatible to 24.0.9+incompatible](https://github.com/aws/amazon-vpc-cni-k8s/pull/2855) (@dependabot)
* Dependency - [upgrade golang to 1.21.8](https://github.com/aws/amazon-vpc-cni-k8s/pull/2847) (@jchen6585)
* Dependency - [Bump google.golang.org/protobuf from 1.32.0 to 1.33.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2848) (@dependabot)
* Feature - [Enhance subnet selection](https://github.com/aws/amazon-vpc-cni-k8s/pull/2714) (@jchen6585)
* Improvement - [Add vpc-id to leaked eni filters](https://github.com/aws/amazon-vpc-cni-k8s/pull/2856) (@jchen6585)
* Testing - [Add missing params to authorize ingress](https://github.com/aws/amazon-vpc-cni-k8s/pull/2849) (@jchen6585)
* Testing - [Integration test suite for Custom Networking + Security Groups for Pods](https://github.com/aws/amazon-vpc-cni-k8s/pull/2818) (@jdn5126)
* Testing - [Fix coredns failing during custom networking tests](https://github.com/aws/amazon-vpc-cni-k8s/pull/2844) (@jchen6585)

## v1.17.1

* Feature - [Send pod name/ns to nodeagent for strict mode](https://github.com/aws/amazon-vpc-cni-k8s/pull/2790) (@jayanthvn)
* Feature - [gRPC call for networkpolicy agent](https://github.com/aws/amazon-vpc-cni-k8s/pull/2785)(@jayanthvn)
* Improvement - [Bump golang.org/x/sys from 0.16.0 to 0.17.0 in /test/agent](https://github.com/aws/amazon-vpc-cni-k8s/pull/2822) (@dependabot)
* Improvement - [Bump google.golang.org/grpc from 1.61.0 to 1.62.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2827) (@dependabot)
* Improvement - [Bump google.golang.org/grpc from 1.61.0 to 1.62.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2827) (@dependabot)
* Improvement - [Bump github.com/aws/aws-sdk-go from 1.49.13 to 1.50.29](https://github.com/aws/amazon-vpc-cni-k8s/pull/2826) (@dependabot)
* Improvement - [Bump k8s.io/apimachinery from 0.29.0 to 0.29.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/2825) (@dependabot)
* Improvement - [make generate; make generate-limits; remove soak tests](https://github.com/aws/amazon-vpc-cni-k8s/pull/2819) (@dependabot)
* Improvement - [Bump github.com/prometheus/client_golang from 1.18.0 to 1.19.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2824) (@dependabot)
* Improvement - [Make vpc cni as master CNI in multus-daemonset-thick.yml](https://github.com/aws/amazon-vpc-cni-k8s/pull/2828) (@raghs-aws)
* Improvement - [Bump github.com/prometheus/client_model from 0.5.0 to 0.6.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2829) (@dependabot)
* Improvement - [Repo controlled build go version](https://github.com/aws/amazon-vpc-cni-k8s/pull/2831) (@xdu31)

## v1.16.4

* Bug - [Revert #2744 to prevent livelock when attempting to increase datastore pool](https://github.com/aws/amazon-vpc-cni-k8s/pull/2810) (@jdn5126 )
* Bug - [Do not allocate IPs or prefixes to trunk ENIs; enable Custom Networking before Security Groups for Pods](https://github.com/aws/amazon-vpc-cni-k8s/pull/2801) (@jdn5126 )
* Bug - [Ignore non-zero cards](https://github.com/aws/amazon-vpc-cni-k8s/pull/2784) (@jchen6585 )
* Documentation - [Added description to list of metrics reported by cni-metrics-helper](https://github.com/aws/amazon-vpc-cni-k8s/pull/2786) (@zachdorame )
* Enhancement - [Bump helm.sh/helm/v3 from 3.14.1 to 3.14.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/2806) (@dependabot )
* Enhancement - [Add validation for MTU, update ANNOTATE_POD_IP README](https://github.com/aws/amazon-vpc-cni-k8s/pull/2798) (@jdn5126 )
* Enhancement - [Update Golang version to 1.21.7; update aws-vpc-cni chart README](https://github.com/aws/amazon-vpc-cni-k8s/pull/2795) (@jdn5126 )
* Enhancement - [Bump helm.sh/helm/v3 from 3.14.0 to 3.14.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/2794) (@jdn5126 )
* Feature - [Pod MTU](https://github.com/aws/amazon-vpc-cni-k8s/pull/2791) (@jchen6585 )

## v1.16.3

* Dependency - [Dependabot updates](https://github.com/aws/amazon-vpc-cni-k8s/pull/2775) (@jdn5126 )
* Dependency - [Upgrade Golang version to 1.21.6](https://github.com/aws/amazon-vpc-cni-k8s/pull/2755) (@jdn5126 )
* Improvement - [Enable ENABLE_V6_EGRESS on Clusters with Mixed IPv6/IPv4 Subnets](https://github.com/aws/amazon-vpc-cni-k8s/pull/2754) (@sergeylanzman )
* Improvement - [cni-metrics-helper add podAnnotation value](https://github.com/aws/amazon-vpc-cni-k8s/pull/2748) (@prysmakou )
* Improvement - [Track max pods, simplify warm IP pool management](https://github.com/aws/amazon-vpc-cni-k8s/pull/2745) (@jdn5126 )
* Improvement - [Faster eni scaleup](https://github.com/aws/amazon-vpc-cni-k8s/pull/2744) (@jchen6585 )

## v1.16.2

* Bug - [Refactor IPTable Rules](https://github.com/aws/amazon-vpc-cni-k8s/pull/2697) (@jchen6585 )
* Bug - [log for DelNetworkReply now differentiates between IPv4 and IPv6 addr…](https://github.com/aws/amazon-vpc-cni-k8s/pull/2742) (@zachdorame )
* Dependency - [revert CNI spec to 0.4.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2757) (@jdn5126 )
* Dependency - [update crypto to patch CVE-2023-48795](https://github.com/aws/amazon-vpc-cni-k8s/pull/2740) (@haouc )
* Dependency - [Dependabot updates: aws-sdk-go, containernetworking/plugins, go-logr, grpc, k8s.io/cli-runtime](https://github.com/aws/amazon-vpc-cni-k8s/pull/2738) (@jdn5126 )
* Improvement - [Iptables mock](https://github.com/aws/amazon-vpc-cni-k8s/pull/2721) (@jchen6585 )

## v1.16.0

* Bug - [check if ipv4Addr or ipv6Addr is empty before calling AnnotatePod()](https://github.com/aws/amazon-vpc-cni-k8s/pull/2702) (@zachdorame )
* Bug - [Fix enabling of Metrics and Introspection Endpoint](https://github.com/aws/amazon-vpc-cni-k8s/pull/2701) (@jdn5126 )
* Cleanup - [swicth grpc deprecated method to new method](https://github.com/aws/amazon-vpc-cni-k8s/pull/2665) (@Icarus9913 )
* Cleanup - [swicth k8s deprecated method to new method](https://github.com/aws/amazon-vpc-cni-k8s/pull/2664) (@Icarus9913 )
* Dependency - [Update golang.org/x/crypto to v0.17.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2719) (@jdn5126 )
* Dependency - [Bump github.com/containerd/containerd from 1.7.6 to 1.7.11](https://github.com/aws/amazon-vpc-cni-k8s/pull/2718) (@dependabot )
* Dependency - [Update upstream CNI plugins to v1.4.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2713) (@jdn5126 )
* Documentation - [Remove hard-coded comment for primary intf](https://github.com/aws/amazon-vpc-cni-k8s/pull/2706) (@jdn5126 )
* Documentation - [Fix Infof/Debugf/Errors to use correct function names](https://github.com/aws/amazon-vpc-cni-k8s/pull/2704) (@dims )
* Feature - [Add parameters for tuning revisionHistory and securityContext](https://github.com/aws/amazon-vpc-cni-k8s/pull/2670) (@bodgit )
* Feature - [Manifest for Multus 4.0.2 thick plugin support](https://github.com/aws/amazon-vpc-cni-k8s/pull/2667) (@jdn5126 )
* Feature - [IPv6 Security Groups for Pods Support](https://github.com/aws/amazon-vpc-cni-k8s/pull/2639) (@jdn5126 )
* Feature - [Prometheus metrics scraping from CNI metrics helper](https://github.com/aws/amazon-vpc-cni-k8s/pull/2603) (@jayanthvn )
* Improvement - [add instance types](https://github.com/aws/amazon-vpc-cni-k8s/pull/2720) (@jchen6585 )
* Improvement - [Update CHANGELOG, charts, and manifests for v1.15.5 release; update aws-vpc-cni ConfigMap default settings](https://github.com/aws/amazon-vpc-cni-k8s/pull/2716) (@jdn5126 )
* Improvement - [adding feature flags to configmap charts](https://github.com/aws/amazon-vpc-cni-k8s/pull/2715) (@haouc )
* Improvement - [No need to set accept_ra or accept_redirects for non-primary interfaces](https://github.com/aws/amazon-vpc-cni-k8s/pull/2708) (@jdn5126 )
* Improvement - [Simplify IPv6 Gateway Calculation](https://github.com/aws/amazon-vpc-cni-k8s/pull/2703) (@jdn5126 )

## v1.15.5

* Bug - [Add watch permission for CNINode resource](https://github.com/aws/amazon-vpc-cni-k8s/pull/2681) (@jdn5126 )
* Improvement - [Upgrade go from 1.21.4 to 1.21.5](https://github.com/aws/amazon-vpc-cni-k8s/pull/2707) (@jchen6585 )
* Improvement - [Dependabot Golang updates, test agent fix](https://github.com/aws/amazon-vpc-cni-k8s/pull/2698) (@jdn5126 )
* Improvement - [Bump aws-sdk-go to v1.48.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/2674) (@jchen6585 )

## v1.15.4

* Documentation - [Update prefix-and-ip-target.md](https://github.com/aws/amazon-vpc-cni-k8s/pull/2658) (@nicolajknudsen )
* Feature - [Upgrade CNI spec from 0.4.0 to 1.0.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2632) (@jdn5126 )
* Improvement - [Upgrade go from 1.21.3 to 1.21.4](https://github.com/aws/amazon-vpc-cni-k8s/pull/2661) (@jdn5126 )
* Improvement - [Refactor AllocENI (#2640)](https://github.com/aws/amazon-vpc-cni-k8s/pull/2656) (@jchen6585 )
* Improvement - [Update Golang Dependencies](https://github.com/aws/amazon-vpc-cni-k8s/pull/2648) (@jdn5126 )
* Improvement - [generate-limits](https://github.com/aws/amazon-vpc-cni-k8s/pull/2634) (@dougbyrne )

## v1.15.3

* Bug - [Fully address CVE-2023-44487](https://github.com/aws/amazon-vpc-cni-k8s/pull/2626) (@jdn5126 )
* Improvement - [feat(chart): Made node agent optional](https://github.com/aws/amazon-vpc-cni-k8s/pull/2623) (@stevehipwell )
* Improvement - [Update Golang to 1.21.3](https://github.com/aws/amazon-vpc-cni-k8s/pull/2616) (@jdn5126 )
* Improvement - [Go module updates and Golang builder image update](https://github.com/aws/amazon-vpc-cni-k8s/pull/2615) (@jdn5126 )

## v1.15.1

* Bug - [Do not patch CNINode for custom networking unless SGPP is enabled](https://github.com/aws/amazon-vpc-cni-k8s/pull/2591) (@jdn5126 )
* Bug - [Pass CNINode scheme to k8s client only](https://github.com/aws/amazon-vpc-cni-k8s/pull/2570) (@jdn5126 )
* Bug - [fix(chart): Switch base64 encoded cniConfig.fileContents to the binaryData](https://github.com/aws/amazon-vpc-cni-k8s/pull/2552) (@VLZZZ )
* Cleanup - [chore: remove refs to deprecated io/ioutil](https://github.com/aws/amazon-vpc-cni-k8s/pull/2541) (@testwill )
* Documentation - [Update example table 'Pod per Prefixes' value](https://github.com/aws/amazon-vpc-cni-k8s/pull/2573) (@rlaisqls )
* Documentation - [Bandwidth plugin with NP is currently unsupported](https://github.com/aws/amazon-vpc-cni-k8s/pull/2572) (@jayanthvn )
* Documentation - [Update the use of privileged flag in aws-vpc-cni manifest](https://github.com/aws/amazon-vpc-cni-k8s/pull/2555) (@jaydeokar )
* Improvement - [Dependabot Updates](https://github.com/aws/amazon-vpc-cni-k8s/pull/2605) (@jdn5126 )
* Improvement - [Update Golang Builder image](https://github.com/aws/amazon-vpc-cni-k8s/pull/2586) (@jdn5126 )
* Improvement - [Add ENABLE_V4_EGRESS env var to control IPv4 egress in IPv6 clusters](https://github.com/aws/amazon-vpc-cni-k8s/pull/2577) (@jdn5126 )
* Improvement - [Reduce API calls](https://github.com/aws/amazon-vpc-cni-k8s/pull/2575) (@jchen6585 )
* Improvement - [Add cni version to userAgent](https://github.com/aws/amazon-vpc-cni-k8s/pull/2566) (@jchen6585 )
* Improvement - [bump controller runtime to 0.16.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/2548) (@jchen6585 )
* Improvement - [Instance limits api pkg](https://github.com/aws/amazon-vpc-cni-k8s/pull/2528) (@jchen6585 )
* Improvement - [Mimic VPC-RC limit struture](https://github.com/aws/amazon-vpc-cni-k8s/pull/2516) (@jchen6585 )
* Metrics - [rename warm pool metrics](https://github.com/aws/amazon-vpc-cni-k8s/pull/2569) (@lnhanks )
* Metrics - [Only metrics](https://github.com/aws/amazon-vpc-cni-k8s/pull/2557) (@lnhanks )
* Testing - [Remove self-managed node group from custom-networking suite](https://github.com/aws/amazon-vpc-cni-k8s/pull/2590) (@jdn5126 )
* Testing - [Integration test cleanup: Security Groups for Pods](https://github.com/aws/amazon-vpc-cni-k8s/pull/2547) (@jdn5126 )

## v1.15.0

* Feature - [Add support for VPC Resource Controller's CNINode (reintroduce #2442)](https://github.com/aws/amazon-vpc-cni-k8s/pull/2503) (@haouc )
* Feature - [Add DISABLE_CONTAINER_V6 to disable IPv6 networking in container network namespaces](https://github.com/aws/amazon-vpc-cni-k8s/pull/2499) (@jdn5126 )
* Feature - [IP_COOLDOWN_PERIOD environment variable for ip cooldown period configuration](https://github.com/aws/amazon-vpc-cni-k8s/pull/2492) (@jchen6585 )
* Improvement - [Fix test kubeconfig, upgrade helm](https://github.com/aws/amazon-vpc-cni-k8s/pull/2509) (@jdn5126 )
* Improvement - [Update instance limits for upcoming vpc-cni release](https://github.com/aws/amazon-vpc-cni-k8s/pull/2506) (@jchen6585 )
* Improvement - [Upgrade controller-runtime to v0.15.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2481) (@jdn5126 )

## v1.14.1

* Improvement - [Update aws-eks-nodeagent image version to v1.0.2](https://github.com/aws/aws-network-policy-agent/pull/51) (@jayanthvn)

## v1.14.0

* Feature - `v1.14.0` introduces Kubernetes Network Policy support. This is accomplished via the `aws-eks-nodeagent` container, which is now present in the `aws-node` pod.

## v1.13.4

* Bug - [RefreshSecurityGroups must be called after unmanaged ENIs are set](https://github.com/aws/amazon-vpc-cni-k8s/pull/2475) (@jdn5126 )
* Bug - [Fix event recorder initialization and add check to log](https://github.com/aws/amazon-vpc-cni-k8s/pull/2467) (@jdn5126 )

## v1.13.3

* Bug - [Decrease memory usage by K8S Clients](https://github.com/aws/amazon-vpc-cni-k8s/pull/2463) (@jdn5126 )
* Documentation - [update docs and CNI logging](https://github.com/aws/amazon-vpc-cni-k8s/pull/2433) (@jdn5126 )
* Improvement - [Updates instance limits including c7gn](https://github.com/aws/amazon-vpc-cni-k8s/pull/2438) (@mmerkes )

## v1.13.2

* Bug - [Sync node security groups to cache before node initialization](https://github.com/aws/amazon-vpc-cni-k8s/pull/2427) (@jdn5126 )
* Improvement - [Fix hard-coded nitro instance types: p4de.24xlarge and c7g.metal](https://github.com/aws/amazon-vpc-cni-k8s/pull/2428) (@jdn5126 )
* Improvement - [Upgrade to Go 1.20 and apply dependabot updates](https://github.com/aws/amazon-vpc-cni-k8s/pull/2412)
* Improvement - [Set iptables mode automatically and deprecate ENABLE_NFTABLES](https://github.com/aws/amazon-vpc-cni-k8s/pull/2402) (@jdn5126 )
* Improvement - [Upgrade client-go and controller-runtime modules](https://github.com/aws/amazon-vpc-cni-k8s/pull/2396) (@jdn5126 )

## v1.13.0

* Bug - [Increase datastore pool at startup](https://github.com/aws/amazon-vpc-cni-k8s/pull/2354) (@jdn5126 )
* Bug - [Deallocate IP address according to warm IP target when multiple enis are present](https://github.com/aws/amazon-vpc-cni-k8s/pull/2368) (@bikashmishra100 )
* Bug - [Return success from CNI DEL when IPAMD is unreachable](https://github.com/aws/amazon-vpc-cni-k8s/pull/2350) (@jdn5126 )
* Bug - [Fix for aws-vpc-cni chart with tolerations to produce syntax valid yaml](https://github.com/aws/amazon-vpc-cni-k8s/pull/2345) (@Bourne-ID )
* Bug - [adding ip check for annotatePod in ipamd](https://github.com/aws/amazon-vpc-cni-k8s/pull/2328) (@jerryhe1999 )
* Feature - [Introduce DISABLE_LEAKED_ENI_CLEANUP to disable leaked ENI cleanup task](https://github.com/aws/amazon-vpc-cni-k8s/pull/2370) (@jdn5126 )
* Feature - [Add IPv6 egress support to eks IPv4 cluster](https://github.com/aws/amazon-vpc-cni-k8s/pull/2361) (@wanyufe )
* Feature - [feat(chart): Refactored image template logic for endpoint flexibility](https://github.com/aws/amazon-vpc-cni-k8s/pull/2335) (@stevehipwell )
* Feature - [add AWS_EC2_ENDPOINT variable for custom endpoint](https://github.com/aws/amazon-vpc-cni-k8s/pull/2326) (@jihunseol )
* Improvement - [Refactor egress-v4-cni plugin to support unit testing](https://github.com/aws/amazon-vpc-cni-k8s/pull/2353) (@wanyufe )
* Improvement - [Update instance limits and core plugins version in preparation for upcoming VPC CNI release](https://github.com/aws/amazon-vpc-cni-k8s/pull/2390) (@jdn5126 )
* Improvement - [refactoring eniconfig func to only take node as parameter](https://github.com/aws/amazon-vpc-cni-k8s/pull/2387) (@haouc )
* Improvement - [Remove go mod download from Dockerfiles](https://github.com/aws/amazon-vpc-cni-k8s/pull/2383) (@jdn5126 )
* Improvement - [Add apiVersion to MY_NODE_NAME](https://github.com/aws/amazon-vpc-cni-k8s/pull/2372) (@jdn5126 )
* Improvement - [install all core CNI plugins via init container](https://github.com/aws/amazon-vpc-cni-k8s/pull/2355) (@jdn5126 )
* Improvement - [Make all the aws vpc cni environmental variables case insensitive](https://github.com/aws/amazon-vpc-cni-k8s/pull/2334) (@jerryhe1999 )
* Improvement - [resource limit on init container in eks addon](https://github.com/aws/amazon-vpc-cni-k8s/issues/2191 ) (@pdeva )
* Testing - [Add integration test for POD v4/v6 egress traffic](https://github.com/aws/amazon-vpc-cni-k8s/pull/2371) (@wanyufe )

## v1.12.6

* Bug - [Fix MTU parameter in egress-v4-cni plugin](https://github.com/aws/amazon-vpc-cni-k8s/pull/2295) (@jdn5126 )
* Documentation - [Fixing the log message to be meaningful](https://github.com/aws/amazon-vpc-cni-k8s/pull/2260) (@rajeeshckr )
* Improvement - [Add bmn-sf1.metal instance support](https://github.com/aws/amazon-vpc-cni-k8s/pull/2286) (@vpineda1996 )
* Improvement - [Support routing to external IPs behind service](https://github.com/aws/amazon-vpc-cni-k8s/pull/2243) (@jdn5126 )
* Improvement - [Use Go 1.19; fix egress-v4-cni MTU parsing, update containerd](https://github.com/aws/amazon-vpc-cni-k8s/pull/2303) (@jdn5126 )
* Improvement - [Added enviroment variable to allow ipamd to manage the ENIs on a non schedulable node](https://github.com/aws/amazon-vpc-cni-k8s/pull/2296) (@rajeeshckr )
* Improvement - [Use GET for IAM Permissions event; update controller-runtime from 0.13.1 to 0.14.4 and client-go from v0.25.5 to v0.26.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/2304) (@jdn5126 )
* Improvement - [Remove old checkpoint migration logic; update containerd version](https://github.com/aws/amazon-vpc-cni-k8s/pull/2307) (@jdn5126 )

## v1.12.5

* Bug - [Handle private IP exceeded error](https://github.com/aws/amazon-vpc-cni-k8s/pull/2210) (@jayanthvn )
* Documentation - [doc: document AWS_VPC_K8S_CNI_LOGLEVEL for cni-metric-helper helm chart](https://github.com/aws/amazon-vpc-cni-k8s/pull/2226) (@csantanapr )
* Documentation - [Added cni-metrics-helper docs](https://github.com/aws/amazon-vpc-cni-k8s/pull/2187) (@0xquark )
* Improvement - [Update golang builder image](https://github.com/aws/amazon-vpc-cni-k8s/pull/2255) (@jdn5126 )
* Improvement - [Update golang builder image](https://github.com/aws/amazon-vpc-cni-k8s/pull/2271) (@jdn5126 )
* Improvement - [run make generate-limits](https://github.com/aws/amazon-vpc-cni-k8s/pull/2235) (@jdn5126 )
* Improvement - [Add M7g, R7g instance](https://github.com/aws/amazon-vpc-cni-k8s/pull/2250) (@Issacwww )
* Improvement - [Update client-go and k8s packages](https://github.com/aws/amazon-vpc-cni-k8s/pull/2204) (@jaydeokar )
* Improvement - [Refactor cni-metrics-helper chart for eks charts release](https://github.com/aws/amazon-vpc-cni-k8s/pull/2201) (@jdn5126 )
* Improvement - [fix: Upgrade to golang.org/x/net@v0.7.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2273) (@ellistarn )

## v1.12.2

* Bug - [Cherry-pick prometheus/client_golang module update to address CVE](https://github.com/aws/amazon-vpc-cni-k8s/pull/2239) (@jdn5126 )
* Improvement - [Minimal base image for cni-metrics-helper minimal base image](https://github.com/aws/amazon-vpc-cni-k8s/pull/2189) (@jdn5126 )

## v1.12.1

* Bug - [Cleanup pod networking resources when IPAMD is unreachable to prevent rule leaking.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2145) (@jdn5126 )
* Bug - [Skip add-on installation when an add-on information is not available](https://github.com/aws/amazon-vpc-cni-k8s/pull/2131) (@sushrk )
* Bug - [Add missing rules when NodePort support is disabled](https://github.com/aws/amazon-vpc-cni-k8s/pull/2026)(@antoninbas )
* Bug - [Fix logging in publisher package](https://github.com/aws/amazon-vpc-cni-k8s/pull/2119) (@jdn5126 )
* Bug - [Fix Crypto package vulnerability](https://github.com/aws/amazon-vpc-cni-k8s/pull/2183) (@jaydeokar )
* Bug - [Fix Crypto package vulnerability](https://github.com/aws/amazon-vpc-cni-k8s/pull/2174) (@jaydeokar )
* Cleanup - [Merging makefile and go.mod from test directory to root directory](https://github.com/aws/amazon-vpc-cni-k8s/pull/2129) (@jerryhe1999 )
* Documentation - [Update troubleshooting docs for node operating system](https://github.com/aws/amazon-vpc-cni-k8s/pull/2132) (@jdn5126 )
* Feature - [ Reporting EC2 API calls metrics through CNI metrics helper](https://github.com/aws/amazon-vpc-cni-k8s/pull/2142) (@jaydeokar )
* Feature - [Added resources block to cni-metrics-helper helm chart](https://github.com/aws/amazon-vpc-cni-k8s/pull/2141) (@jcogilvie )
* Feature - [CLUSTER_ENDPOINT can now be specified to allow the VPC CNI to initialize before kube-proxy has finished setting up cluster IP routes ](https://github.com/aws/amazon-vpc-cni-k8s/pull/2138) (@bwagner5 )
* Improvement - [Move VPC CNI and VPC CNI init images to use EKS minimal base image.](https://github.com/aws/amazon-vpc-cni-k8s/pull/2146) (@jdn5126 )
* Improvement - [Updating helm chart as per helm v3 standard](https://github.com/aws/amazon-vpc-cni-k8s/pull/2144) (@jaydeokar )
* Improvement - [Update golang to 1.19.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/2147) (@jayanthvn )
* Testing - [Fixes to automation runs](https://github.com/aws/amazon-vpc-cni-k8s/pull/2148) (@jdn5126 )
* Testing - [Fix environment variable name in update-cni-image script](https://github.com/aws/amazon-vpc-cni-k8s/pull/2136) (@sushrk )

## v1.12.0

* Bug - [Remove extra decrement of totalIP count](https://github.com/aws/amazon-vpc-cni-k8s/pull/2042/files) (@jayanthvn )
* Documentation - [Update readme with slack channel ](https://github.com/aws/amazon-vpc-cni-k8s/pull/2111) (@jayanthvn )
* Documentation - [Fix ENIConfig keys in values.yaml](https://github.com/aws/amazon-vpc-cni-k8s/pull/1989) (@chotiwat )
* Improvement - [switch to use state file for IP allocation pool management](https://github.com/aws/amazon-vpc-cni-k8s/pull/2110) (@M00nF1sh )
* Improvement - [explicitly request NET_RAW capabilities in CNI manifests ](https://github.com/aws/amazon-vpc-cni-k8s/pull/2063) (@JingmingGuo )
* Improvement - [Reduce startup latency by removing some unneeded sleeps](https://github.com/aws/amazon-vpc-cni-k8s/pull/2104) (@bwagner5 )
* New Instance Support - [Add trn1 limits](https://github.com/aws/amazon-vpc-cni-k8s/pull/2092) (@cartermckinnon )
* Testing - [fix metrics-helper test to detach role policy early](https://github.com/aws/amazon-vpc-cni-k8s/pull/2121) (@sushrk )
* Testing - [Use GetNodes in metrics-helper; explicitly install latest addon](https://github.com/aws/amazon-vpc-cni-k8s/pull/2093/files) (@jdn5126 )
* Testing - [refine all github workflows](https://github.com/aws/amazon-vpc-cni-k8s/pull/2090) (@M00nF1sh )
* Testing - [Resolve flakiness in IPAMD warm target tests](https://github.com/aws/amazon-vpc-cni-k8s/pull/2112) (@jdn5126 )
* Testing - [VPC CNI Integration Test Fixes](https://github.com/aws/amazon-vpc-cni-k8s/pull/2105)  (@jdn5126 )
* Testing - [Update CNI canary integration test and cleanup for ginkgo v2](https://github.com/aws/amazon-vpc-cni-k8s/pull/2088) (@jdn5126 )

## v1.11.5

* Bug - [Handle pod deletion when PrevResult has VLAN 0](https://github.com/aws/amazon-vpc-cni-k8s/pull/2323) (@jdn5126 )

## v1.11.4

* Improvement - [update aws-node clusterrole permissions](https://github.com/aws/amazon-vpc-cni-k8s/pull/2058) (@sushrk)
* Improvement - [IPAMD optimizations and makefile changes](https://github.com/aws/amazon-vpc-cni-k8s/pull/1975) (@jayanthvn)
* Documentation - [Fix minor typo on documentation](https://github.com/aws/amazon-vpc-cni-k8s/pull/2059) (@guikcd)
* Documentation - [Fixing prefixes per ENI value in example](https://github.com/aws/amazon-vpc-cni-k8s/pull/2060) (@mkarakas)
* New release - [multus manifest for release v3.9.0-eksbuild.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/2057) (@sushrk)
* Bug - [Setting AWS_VPC_K8S_CNI_RANDOMIZESNAT to the default value](https://github.com/aws/amazon-vpc-cni-k8s/pull/2028) (@vgunapati)
* New instance support - [Updated new instances](https://github.com/aws/amazon-vpc-cni-k8s/pull/2062) (@jayanthvn)

## v1.11.3

* Improvement -  [Increase cpu requests limit](https://github.com/aws/amazon-vpc-cni-k8s/pull/2040) (@vikasmb)
* Bugfix      -  [Re-use logger instance](https://github.com/aws/amazon-vpc-cni-k8s/pull/2031) (@vikasmb)
* Improvement -  [Add event recorder utils to raise aws-node pod events](https://github.com/aws/amazon-vpc-cni-k8s/pull/1536) (@sushrk)
* Improvement -  [chart: Add extraVolumes and extraVolumeMounts](https://github.com/aws/amazon-vpc-cni-k8s/pull/1949) (@jkroepke)
* Bugfix -       [Fix cni panic due to pod.Annotations is a nil map](https://github.com/aws/amazon-vpc-cni-k8s/pull/1947) (@Downager)

## v1.11.2

* Improvement -  [Updated golang to Go 1.18](https://github.com/aws/amazon-vpc-cni-k8s/pull/1991) (@orsenthil)
* Improvement -  [Updated containernetworking/cni version to 0.8.1 to address CVE-2021-20206](https://github.com/aws/amazon-vpc-cni-k8s/pull/1996) (@orsenthil)
* Improvement -  [Updated CNI Plugins to v1.1.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/1997) (@orsenthil)

# v1.11.1

Was Skipped

## v1.11.0

* Feature - [Support new SGPP standard mode](https://github.com/aws/amazon-vpc-cni-k8s/pull/1907) (@M00nF1sh )
* Feature - [IPv4 Randomize SNAT support for IPv6 pods](https://github.com/aws/amazon-vpc-cni-k8s/pull/1903) (@achevuru)
* Feature - [Respect existing ENIConfig label if set on node](https://github.com/aws/amazon-vpc-cni-k8s/pull/1596) (@backjo)
* Improvement - [Timeout and reconcile when checking API server connectivity](https://github.com/aws/amazon-vpc-cni-k8s/pull/1943)
(@prateekgogia)
* Improvement - [Improve startup performance of IPAMD](https://github.com/aws/amazon-vpc-cni-k8s/pull/1855) (@backjo)
* Improvement - [Record pod metadata and allocationTime in IP allocation state file](https://github.com/aws/amazon-vpc-cni-k8s/pull/1958) (@M00nF1sh )
* Bug - [Fixes node label error handling](https://github.com/aws/amazon-vpc-cni-k8s/pull/1892) & [revert to use update for node label update](https://github.com/aws/amazon-vpc-cni-k8s/pull/1959) (@jayanthvn, @M00nF1sh )
       (#1959)
* Bug - [IPAMD throw an error on configuration validation failure](https://github.com/aws/amazon-vpc-cni-k8s/pull/1698) (@veshij)
* Cleanup - [refactoring DataStore.GetStats to simplify adding new fields](https://github.com/aws/amazon-vpc-cni-k8s/pull/1704) (@veshij)

## v1.10.3

* Improvement - [Upgrade AWS SDK GO](https://github.com/aws/amazon-vpc-cni-k8s/pull/1944) (@jayanthvn)
* Improvement - [C7g instances support](https://github.com/aws/amazon-vpc-cni-k8s/pull/1940) (@jayanthvn)
* Improvement - [Enable Prefix Delegation on Bare metal instances](https://github.com/aws/amazon-vpc-cni-k8s/pull/1937) (@achevuru)
* Bugfix - [Fix dependabot high sev issue caused by GoGo protobuf](https://github.com/aws/amazon-vpc-cni-k8s/pull/1942) (@jayanthvn)
* Bugfix - [Fixed empty netns bug](https://github.com/aws/amazon-vpc-cni-k8s/pull/1941 ) (@cgchinmay)

## v1.10.2
* Improvement - [Fetch Region and CLUSTER_ID information from cni-metrics-helper env](https://github.com/aws/amazon-vpc-cni-k8s/pull/1715) (@cgchinmay )
* Improvement - [Add VlanId in the cmdAdd Result struct](https://github.com/aws/amazon-vpc-cni-k8s/pull/1705) (@cgchinmay )
* Improvement - [Update Insufficient IP address logic in ipamd](https://github.com/aws/amazon-vpc-cni-k8s/pull/1773) (@cgchinmay )
* Improvement - [go version updated to 1.17](https://github.com/aws/amazon-vpc-cni-k8s/pull/1832) (@cgchinmay )
* Improvement - [use public ecr for AL2](https://github.com/aws/amazon-vpc-cni-k8s/pull/1804) (@vikasmb )
* Improvement - [remove set -x from bash, add -Ss to curl](https://github.com/aws/amazon-vpc-cni-k8s/pull/1802) (@skpy )
* Bug - [Fix condition for disable provisioning](https://github.com/aws/amazon-vpc-cni-k8s/pull/1823) (@jayanthvn )

## v1.10.1
* Bug - [Use IMDSv2 token when fetching node ip in entrypoint](https://github.com/aws/amazon-vpc-cni-k8s/pull/1727) (#1727, [@chlunde](https://github.com/chlunde))

## v1.10.0
* Feature - [IPv6 Support](https://github.com/aws/amazon-vpc-cni-k8s/pull/1587) (#1587, [@achevuru](https://github.com/achevuru))
* Enhancement - [Handle delays tied to V6 interfaces](https://github.com/aws/amazon-vpc-cni-k8s/pull/1631) (#1631, [@achevuru](https://github.com/achevuru))
* Enhancement - [Support for Bandwidth Plugin](https://github.com/aws/amazon-vpc-cni-k8s/pull/1560) (#1560, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Knob to enable bandwidth plugin](https://github.com/aws/amazon-vpc-cni-k8s/pull/1580) (#1580, [@jayanthvn](https://github.com/jayanthvn))
* Testing - [IPv6 Integration test suite](https://github.com/aws/amazon-vpc-cni-k8s/pull/1658) (#1658, [@achevuru](https://github.com/achevuru))

## v1.9.3
* Improvement - [Update golang](https://github.com/aws/amazon-vpc-cni-k8s/pull/1665) (#1665, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [Pod startup latency with Calico and EKS](https://github.com/aws/amazon-vpc-cni-k8s/pull/1629) (#1629, [@jayanthvn](https://github.com/jayanthvn))
* Bug - [Make error count granular](https://github.com/aws/amazon-vpc-cni-k8s/pull/1651) (#1651, [@jayanthvn](https://github.com/jayanthvn))
* Bug - [ServiceAccount should precede DaemonSet in yaml aws](https://github.com/aws/amazon-vpc-cni-k8s/pull/1637) (#1637, [@sramabad1](https://github.com/sramabad1))
* Testing - [Enable unit tests upon PR to release branch](https://github.com/aws/amazon-vpc-cni-k8s/pull/1684) (#1684, [@vikasmb](https://github.com/vikasmb))
* Testing - [Upgrade EKS cluster version](https://github.com/aws/amazon-vpc-cni-k8s/pull/1680) (#1680, [@vikasmb](https://github.com/vikasmb))

## v1.9.1
* Enhancement - [Support DISABLE_NETWORK_RESOURCE_PROVISIONING](https://github.com/aws/amazon-vpc-cni-k8s/pull/1586) (#1586, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Allow reconciler retry for InsufficientCIDR EC2 error](https://github.com/aws/amazon-vpc-cni-k8s/pull/1585) (#1585, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Support for setting no_manage=false](https://github.com/aws/amazon-vpc-cni-k8s/pull/1607) (#1607, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Support for m6i instances](https://github.com/aws/amazon-vpc-cni-k8s/pull/1601) (#1601, [@causton81](https://github.com/causton81))
* Bug - [Fallback for get hypervisor type and eni ipv4 limits](https://github.com/aws/amazon-vpc-cni-k8s/pull/1616) (#1616, [@jayanthvn](https://github.com/jayanthvn))
* Bug - [fix typo and regenerate limits file ](https://github.com/aws/amazon-vpc-cni-k8s/pull/1597) (#1597, [@jayanthvn](https://github.com/jayanthvn))
* Testing - [UTs for no_manage=false](https://github.com/aws/amazon-vpc-cni-k8s/pull/1612) (#1612, [@jayanthvn](https://github.com/jayanthvn))
* Testing - [Run integration test on release branch](https://github.com/aws/amazon-vpc-cni-k8s/pull/1615) (#1615, [@vikasmb](https://github.com/vikasmb))

## v1.9.0
* Enhancement - [EC2 sdk model override](https://github.com/aws/amazon-vpc-cni-k8s/pull/1508) (#1508, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Prefix Delegation feature support](https://github.com/aws/amazon-vpc-cni-k8s/pull/1516) (#1516, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Header formatting for env variable](https://github.com/aws/amazon-vpc-cni-k8s/pull/1522) (#1522, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [non-nitro instances init issues](https://github.com/aws/amazon-vpc-cni-k8s/pull/1527) (#1527, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Add metrics for total prefix count and ips used per cidr](https://github.com/aws/amazon-vpc-cni-k8s/pull/1530) (#1530, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Update documentation for PD](https://github.com/aws/amazon-vpc-cni-k8s/pull/1540) (#1540, [@jayanthvn](https://github.com/jayanthvn))
* Enhancement - [Update SDK Go version](https://github.com/aws/amazon-vpc-cni-k8s/pull/1544) (#1544, [@jayanthvn](https://github.com/jayanthvn))

## v1.8.0
* Bug - [Use symmetric return path for non-VPC traffic - alternate solution](https://github.com/aws/amazon-vpc-cni-k8s/pull/1475) (#1475, [@kishorj](https://github.com/kishorj))
* Bug - [Gracefully handle failed ENI SG update](https://github.com/aws/amazon-vpc-cni-k8s/pull/1341) (#1341, [@jayanthvn](https://github.com/jayanthvn))
* Bug - [Fix CNI crashing when there is no available IP addresses](https://github.com/aws/amazon-vpc-cni-k8s/pull/1499) (#1499, [@M00nF1sh](https://github.com/M00nF1sh))
* Bug - [Use primary ENI SGs if SG is null for Custom networking](https://github.com/aws/amazon-vpc-cni-k8s/pull/1259) (#1259, [@jayanthvn](https://github.com/jayanthvn))
* Bug - [Don't cache dynamic VPC IPv4 CIDR info](https://github.com/aws/amazon-vpc-cni-k8s/pull/1113) (#1113, [@anguslees](https://github.com/anguslees))
* Improvement - [Address Excessive API Server calls from CNI Pods](https://github.com/aws/amazon-vpc-cni-k8s/pull/1419) (#1419, [@achevuru](https://github.com/achevuru))
* Improvement - [refine ENI tagging logic](https://github.com/aws/amazon-vpc-cni-k8s/pull/1482) (#1482, [@M00nF1sh](https://github.com/M00nF1sh))
* Improvement - [Change tryAssignIPs to assign up to configured WARM_IP_TARGET](https://github.com/aws/amazon-vpc-cni-k8s/pull/1279) (#1279, [@jacksontj](https://github.com/jacksontj))
* Improvement - [Use regional STS endpoint](https://github.com/aws/amazon-vpc-cni-k8s/pull/1332) (#1332, [@nithu0115](https://github.com/nithu0115))
* Improvement - [Update containernetworking dependencies](https://github.com/aws/amazon-vpc-cni-k8s/pull/1200) (#1200, [@mogren](https://github.com/mogren))
* Improvement - [Split Calico manifest into two](https://github.com/aws/amazon-vpc-cni-k8s/pull/1410) (#1410, [@caseydavenport](https://github.com/caseydavenport))
* Improvement - [Update Calico manifest to support ARM & AMD](https://github.com/aws/amazon-vpc-cni-k8s/pull/1282) (#1282, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [Auto gen of AWS CNI, metrics helper and calico artifacts through helm](https://github.com/aws/amazon-vpc-cni-k8s/pull/1271) (#1271, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [Refactor EC2 Metadata IMDS code](https://github.com/aws/amazon-vpc-cni-k8s/pull/1225) (#1225, [@anguslees](https://github.com/anguslees))
* Improvement - [Unnecessary logging for each CNI invocation](https://github.com/aws/amazon-vpc-cni-k8s/pull/1469) (#1469, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [New instance types](https://github.com/aws/amazon-vpc-cni-k8s/pull/1463) (#1463, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [Use 'exec' ENTRYPOINTs](https://github.com/aws/amazon-vpc-cni-k8s/pull/1432) (#1432, [@anguslees](https://github.com/anguslees))
* Improvement - [Fix logging texts for ENI cleanup](https://github.com/aws/amazon-vpc-cni-k8s/pull/1209) (#1209, [@mogren](https://github.com/mogren))
* Improvement - [Remove Duplicated vlan IPTable rules](https://github.com/aws/amazon-vpc-cni-k8s/pull/1208) (#1208, [@mogren](https://github.com/mogren))
* Improvement - [Minor code cleanup](https://github.com/aws/amazon-vpc-cni-k8s/pull/1198) (#1198, [@mogren](https://github.com/mogren))
* HelmChart - [Adding flags to support overriding container runtime endpoint.](https://github.com/aws/amazon-vpc-cni-k8s/pull/1443) (#1443, [@haouc](https://github.com/haouc))
* HelmChart - [Add podLabels to amazon-vpc-cni chart](https://github.com/aws/amazon-vpc-cni-k8s/pull/1440) (#1440, [@haouc](https://github.com/haouc))
* HelmChart - [Add workflow to sync aws-vpc-cni helm chart to eks-charts](https://github.com/aws/amazon-vpc-cni-k8s/pull/1430) (#1430, [@fawadkhaliq](https://github.com/fawadkhaliq))
* Testing - [Remove validation of VPC CIDRs from ip rules](https://github.com/aws/amazon-vpc-cni-k8s/pull/1476) (#1476, [@kishorj](https://github.com/kishorj))
* Testing - [Updated agent version](https://github.com/aws/amazon-vpc-cni-k8s/pull/1474) (#1474, [@cgchinmay](https://github.com/cgchinmay))
* Testing - [Fix for CI failure](https://github.com/aws/amazon-vpc-cni-k8s/pull/1470) (#1470, [@achevuru](https://github.com/achevuru))
* Testing - [Binary for mtu and veth prefix check](https://github.com/aws/amazon-vpc-cni-k8s/pull/1458) (#1458, [@cgchinmay](https://github.com/cgchinmay))
* Testing - [add test to verify cni-metrics-helper puts metrics to CW](https://github.com/aws/amazon-vpc-cni-k8s/pull/1461) (#1461, [@abhipth](https://github.com/abhipth))
* Testing - [add e2e test for security group for pods](https://github.com/aws/amazon-vpc-cni-k8s/pull/1459) (#1459, [@abhipth](https://github.com/abhipth))
* Testing - [Added Test cases for EnvVars check on CNI daemonset](https://github.com/aws/amazon-vpc-cni-k8s/pull/1431) (#1431, [@cgchinmay](https://github.com/cgchinmay))
* Testing - [add test to verify host networking setup & cleanup](https://github.com/aws/amazon-vpc-cni-k8s/pull/1457) (#1457, [@abhipth](https://github.com/abhipth))
* Testing - [Runners failing because of docker permissions](https://github.com/aws/amazon-vpc-cni-k8s/pull/1456) (#1456, [@jayanthvn](https://github.com/jayanthvn))
* Testing - [decouple test helper input struct from netlink library](https://github.com/aws/amazon-vpc-cni-k8s/pull/1455) (#1455, [@abhipth](https://github.com/abhipth))
* Testing - [add custom networking e2e test suite](https://github.com/aws/amazon-vpc-cni-k8s/pull/1445) (#1445, [@abhipth](https://github.com/abhipth))
* Testing - [add integration test for ipamd env variables](https://github.com/aws/amazon-vpc-cni-k8s/pull/1453) (#1453, [@abhipth](https://github.com/abhipth))
* Testing - [add agent for testing pod networking](https://github.com/aws/amazon-vpc-cni-k8s/pull/1448) (#1448, [@abhipth](https://github.com/abhipth))
* Testing - [fix format of commited code to fix unit test step](https://github.com/aws/amazon-vpc-cni-k8s/pull/1449) (#1449, [@abhipth](https://github.com/abhipth))
* Testing - [Unblocks Github Action Integration Tests](https://github.com/aws/amazon-vpc-cni-k8s/pull/1435) (#1435, [@couralex6](https://github.com/couralex6))
* Testing - [add warm ENI/IP target integration tests](https://github.com/aws/amazon-vpc-cni-k8s/pull/1438) (#1438, [@abhipth](https://github.com/abhipth))
* Testing - [add service connectivity test](https://github.com/aws/amazon-vpc-cni-k8s/pull/1436) (#1436, [@abhipth](https://github.com/abhipth))
* Testing - [add network connectivity test](https://github.com/aws/amazon-vpc-cni-k8s/pull/1424) (#1424, [@abhipth](https://github.com/abhipth))
* Testing - [add ginkgo automation framework](https://github.com/aws/amazon-vpc-cni-k8s/pull/1416) (#1416, [@abhipth](https://github.com/abhipth))
* Testing - [Add some test coverage to allocating ENIs](https://github.com/aws/amazon-vpc-cni-k8s/pull/1234) (#1234, [@mogren](https://github.com/mogren))
* Testing - [Add some minimal tests to metrics](https://github.com/aws/amazon-vpc-cni-k8s/pull/1228) (#1228, [@mogren](https://github.com/mogren))


## v1.7.10

* Improvement - Multi card support - Prevent route override for primary ENI across multi-cards ENAs (#1396 , [@jayanthvn](https://github.com/Jayanthvn))

## v1.7.9

* Improvement - [Adds http timeout to aws sessions](https://github.com/aws/amazon-vpc-cni-k8s/pull/1370) (#1370 , [@couralex6](https://github.com/couralex6))
* Improvement - [Switch calico to be deployed with the Tigera operator](https://github.com/aws/amazon-vpc-cni-k8s/pull/1297) (#1297 by [@tmjd](https://github.com/tmjd))
* Improvement - [Update calico to v3.17.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/1328) (#1328 , [@lwr20](https://github.com/lwr20))
* Improvement - [update plugins to v0.9.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/1362) (#1362 , [@fr0stbyte](https://github.com/fr0stbyte))
* Improvement - [update github.com/containernetworking/plugins to v0.9.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/1350) (#1350 , [@fr0stbyte](https://github.com/fr0stbyte))
* Bug - [Fix regex match for getting primary interface](https://github.com/aws/amazon-vpc-cni-k8s/pull/1311) (#1311 , [@jayanthvn](https://github.com/Jayanthvn))
* Bug - [Output to stderr when no log file path is passed](https://github.com/aws/amazon-vpc-cni-k8s/pull/1275) (#1275 , [@couralex6](https://github.com/couralex6))
* Bug - [Fix deletion of hostVeth rule for pods using security group](https://github.com/aws/amazon-vpc-cni-k8s/pull/1376) (#1376 , [@SaranBalaji90](https://github.com/SaranBalaji90))

## v1.7.8

* Improvement - [Replace DescribeNetworkInterfaces with paginated version](https://github.com/aws/amazon-vpc-cni-k8s/pull/1333) (#1333, [@haouc](https://github.com/haouc))

## v1.7.7

* Bug - [Rearrange Pod deletion workflow](https://github.com/aws/amazon-vpc-cni-k8s/pull/1315) (#1315, [@SaranBalaji90](https://github.com/SaranBalaji90))

## v1.7.6

* Improvement - [Avoid detaching EFA ENIs](https://github.com/aws/amazon-vpc-cni-k8s/pull/1237) (#1237 , [@mogren](https://github.com/mogren))
* Improvement - [Add t4g instance type](https://github.com/aws/amazon-vpc-cni-k8s/pull/1219) (#1219 , [@mogren](https://github.com/mogren))
* Improvement - [Add p4d.24xlarge instance type](https://github.com/aws/amazon-vpc-cni-k8s/pull/1238) (#1238 , [@mogren](https://github.com/mogren))
* Improvement - [Update calico to v3.16.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/1235) (#1235 , [@lwr20](https://github.com/lwr20))
* Improvement - [Update readme on stdout support for plugin log file](https://github.com/aws/amazon-vpc-cni-k8s/pull/1251) (#1251 , [@jayanthvn](https://github.com/jayanthvn))
* Bug - [Make p3dn.24xlarge examples more realistic](https://github.com/aws/amazon-vpc-cni-k8s/pull/1263) (#1263 , [@mogren](https://github.com/mogren))
* Bug - [Make sure we have space for a trunk ENI](https://github.com/aws/amazon-vpc-cni-k8s/pull/1210) (#1210 , [@mogren](https://github.com/mogren))
* Bug - [Update README for DISABLE_TCP_EARLY_DEMUX](https://github.com/aws/amazon-vpc-cni-k8s/pull/1273) (#1273 , [@SaranBalaji90](https://github.com/SaranBalaji90))
* Bug - [Update p4 instance limits](https://github.com/aws/amazon-vpc-cni-k8s/pull/1289) (#1289 , [@jayanthvn](https://github.com/Jayanthvn))

## v1.7.5

* Bug - [Match primary ENI IP correctly](https://github.com/aws/amazon-vpc-cni-k8s/pull/1247) (#1247 , [@mogren](https://github.com/mogren))

## v1.7.4

* Bug - [Ignore error on enabling TCP early demux for old kernels](https://github.com/aws/amazon-vpc-cni-k8s/pull/1242) (#1242, [@mogren](https://github.com/mogren))

## v1.7.3

* Bug - [Add support to toggle TCP early demux](https://github.com/aws/amazon-vpc-cni-k8s/pull/1212) (#1212, [@SaranBalaji90](https://github.com/SaranBalaji90))

## v1.7.2

* Bug - [Avoid deleting ENIs being created by older CNI versions](https://github.com/aws/amazon-vpc-cni-k8s/pull/1109) (#1109, [@jayanthvn](https://github.com/jayanthvn))
* Bug - [Add iptables fix and update to v1.7.x](https://github.com/aws/amazon-vpc-cni-k8s/pull/1187) (#1187, [@mogren](https://github.com/mogren))
* Bug - [Handle stale IMDS metadata for secondary IPs](https://github.com/aws/amazon-vpc-cni-k8s/pull/1177) (#1177, [@mogren](https://github.com/mogren))
* Bug - [Mount /run/xtables.lock to prevent unwanted race conditions](https://github.com/aws/amazon-vpc-cni-k8s/pull/1186) (#1186, [@kgtw](https://github.com/kgtw))
* Bug - [Make a deep copy for introspection](https://github.com/aws/amazon-vpc-cni-k8s/pull/1179) (#1179, [@mogren](https://github.com/mogren))
* Bug - [Wait for ENI and secondary IPs](https://github.com/aws/amazon-vpc-cni-k8s/pull/1174) (#1174, [@mogren](https://github.com/mogren))
* Improvement - [Update Calico images to v3.15.1 & set routeSource=WorkloadIPs for v1.7](https://github.com/aws/amazon-vpc-cni-k8s/pull/1182) (#1182, [@realgaurav](https://github.com/realgaurav))
* Improvement - [Update Calico to v3.15.1 & set routeSource=WorkloadIPs](https://github.com/aws/amazon-vpc-cni-k8s/pull/1165) (#1165, [@realgaurav](https://github.com/realgaurav))
* Improvement - [Clean up go lint warnings](https://github.com/aws/amazon-vpc-cni-k8s/pull/1162) (#1162, [@mogren](https://github.com/mogren))
* Improvement - [Update SG on secondary ENIs](https://github.com/aws/amazon-vpc-cni-k8s/pull/1098) (#1098, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [Fix device number and update table name the device index](https://github.com/aws/amazon-vpc-cni-k8s/pull/1071) (#1071, [@mogren](https://github.com/mogren))

## v1.7.1

* Bug - [Calico deletes routes when using CNI v1.7.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/1166) (#1166, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [enable manual override for VERSION in images](https://github.com/aws/amazon-vpc-cni-k8s/pull/1156) (#1156, [@nprab428](https://github.com/nprab428))

## v1.7.0

* Improvement - [Reject version skew between gRPC client and server](https://github.com/aws/amazon-vpc-cni-k8s/pull/1141) (#1141, [@anguslees](https://github.com/anguslees))
* Improvement - [Write to IPAM checkpoint file immediately after reading from CRI](https://github.com/aws/amazon-vpc-cni-k8s/pull/1140) (#1140, [@anguslees](https://github.com/anguslees))
* Improvement - [Fix a log message](https://github.com/aws/amazon-vpc-cni-k8s/pull/1138) (#1138, [@anguslees](https://github.com/anguslees))
* Improvement - [Add ipamd changes for sg support](https://github.com/aws/amazon-vpc-cni-k8s/pull/1126) (#1126, [@mogren](https://github.com/mogren))
* Improvement - [Add support to setup pod network using VLANss](https://github.com/aws/amazon-vpc-cni-k8s/pull/1125) (#1125, [@SaranBalaji90](https://github.com/SaranBalaji90))
* Improvement - [Improve CRI->checkpoint logic in the face of downgrades](https://github.com/aws/amazon-vpc-cni-k8s/pull/1123) (#1123, [@anguslees](https://github.com/anguslees))
* Improvement - [Slash and burn unused code](https://github.com/aws/amazon-vpc-cni-k8s/pull/1115) (#1115, [@anguslees](https://github.com/anguslees))
* Improvement - [Remove references to unused metadata `owner-id`](https://github.com/aws/amazon-vpc-cni-k8s/pull/1111) (#1111, [@anguslees](https://github.com/anguslees))
* Improvement - [Remove old pre-1.3 migration code](https://github.com/aws/amazon-vpc-cni-k8s/pull/1110) (#1110, [@anguslees](https://github.com/anguslees))
* Improvement - [Enable log config for the metrics agent](https://github.com/aws/amazon-vpc-cni-k8s/pull/1104) (#1104, [@mogren](https://github.com/mogren))
* Improvement - [Refactor ENI limit struct](https://github.com/aws/amazon-vpc-cni-k8s/pull/1035) (#1035, [@mogren](https://github.com/mogren))
* Improvement - [Use sed as a stream editor and redirect to file](https://github.com/aws/amazon-vpc-cni-k8s/pull/1069) (#1069, [@willejs](https://github.com/willejs))
* Improvement - [JSON output format for the entrypoint script](https://github.com/aws/amazon-vpc-cni-k8s/pull/1066) (#1066, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [Use install command instead of cp](https://github.com/aws/amazon-vpc-cni-k8s/pull/1061) (#1061, [@mogren](https://github.com/mogren))
* Improvement - [Updated manifest configs with default env vars](https://github.com/aws/amazon-vpc-cni-k8s/pull/1057) (#1057, [@saiteja313](https://github.com/saiteja313))
* Improvement - [Default to random-fully](https://github.com/aws/amazon-vpc-cni-k8s/pull/1048) (#1048, [@mogren](https://github.com/mogren))
* Improvement - [Update probe settings](https://github.com/aws/amazon-vpc-cni-k8s/pull/1028) (#1028, [@mogren](https://github.com/mogren))
* Improvement - [Added warning if delete on termination is set to false for the primary ENI](https://github.com/aws/amazon-vpc-cni-k8s/pull/1024) (#1024, [@jayanthvn](https://github.com/jayanthvn))
* Improvement - [Limit scope of logs writable by ipamd container](https://github.com/aws/amazon-vpc-cni-k8s/pull/987) (#987, [@anguslees](https://github.com/anguslees))
* Improvement - [Autogenerate per-region YAML manifests from a common template](https://github.com/aws/amazon-vpc-cni-k8s/pull/986) (#986, [@anguslees](https://github.com/anguslees))
* Improvement - [Persist IPAM state to local file and use across restarts](https://github.com/aws/amazon-vpc-cni-k8s/pull/972) (#972, [@anguslees](https://github.com/anguslees))
* Improvement - [Add init container](https://github.com/aws/amazon-vpc-cni-k8s/pull955) (#955, [@mogren](https://github.com/mogren))
* Improvement - [Refresh subnet/CIDR information periodically](https://github.com/aws/amazon-vpc-cni-k8s/pull/903) (#903, [@nithu0115](https://github.com/nithu0115))
* Docs - [Changed data type for variables in README](https://github.com/aws/amazon-vpc-cni-k8s/pull/1116) (#1116, [@abhinavmpandey08](https://github.com/abhinavmpandey08))
* Docs - [Fix docs links for cni-metrics-agent](https://github.com/aws/amazon-vpc-cni-k8s/pull/1072) (#1072, [@mogren](https://github.com/mogren))
* Testing - [Create script to run all release tests](https://github.com/aws/amazon-vpc-cni-k8s/pull/1106) (#1106, [@bnapolitan](https://github.com/bnapolitan))
* Testing - [Cover bottlerocket cluster test](https://github.com/aws/amazon-vpc-cni-k8s/pull/1096) (#1096, [@bnapolitan](https://github.com/bnapolitan))
* Testing - [Introduce automated performance testing](https://github.com/aws/amazon-vpc-cni-k8s/pull/1068) (#1068, [@bnapolitan](https://github.com/bnapolitan))
* Testing - [scripts/lib: bump up tester to v1.4.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/1065) (#1065, [@gyuho](https://github.com/gyuho))
* Testing - [Add parallel testing to conformance](https://github.com/aws/amazon-vpc-cni-k8s/pull/1018) (#1018, [@bnapolitan](https://github.com/bnapolitan))
* Testing - [Cache go packages in CircleCI](https://github.com/aws/amazon-vpc-cni-k8s/pull/1017) (#1017, [@bnapolitan](https://github.com/bnapolitan))
* Testing - [Create roles by default for e2e test cluster creation](https://github.com/aws/amazon-vpc-cni-k8s/pull/994) (#994, [@bnapolitan](https://github.com/bnapolitan))
* Bug - [Use limits from API for g4dn.16xlarge](https://github.com/aws/amazon-vpc-cni-k8s/pull/1086) (#1086, [@mogren](https://github.com/mogren))
* Bug - [Make metrics-helper docker logging statement multi-arch compatible](https://github.com/aws/amazon-vpc-cni-k8s/pull/1067) (#1067, [@nprab428](https://github.com/nprab428))

## v1.6.3
* Bug - [Handle stale instance metadata](https://github.com/aws/amazon-vpc-cni-k8s/pull/1011) (#1011, [@mogren](https://github.com/mogren))
* Improvement - [Add support for c5a and c5ad](https://github.com/aws/amazon-vpc-cni-k8s/pull/1003) (#1003, [@mogren](https://github.com/mogren))
* Improvement - [Make the aws-cni-support.sh executable](https://github.com/aws/amazon-vpc-cni-k8s/pull/1007) (#1007, [@jayanthvn](https://github.com/jayanthvn))

## v1.6.2
* Bug - [Add WithNoProxy to ignore proxies in gRPC connections when using unix sockets](https://github.com/aws/amazon-vpc-cni-k8s/pull/980) (#980, [@nithu0115](https://github.com/nithu0115))
* Improvement - [Fix order of file copies in entrypoint.sh](https://github.com/aws/amazon-vpc-cni-k8s/pull/935) (#935, [@dthorsen](https://github.com/dthorsen))
* Improvement - [Check all errors and log appropriately](https://github.com/aws/amazon-vpc-cni-k8s/pull/939) (#939, [@mogren](https://github.com/mogren))
* Improvement - [Add MTU and RPFilter configs to debug](https://github.com/aws/amazon-vpc-cni-k8s/pull/954) (#954, [@mogren](https://github.com/mogren))
* Improvement - [Bump aws-k8s-tester to v1.2.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/978) (#978, [@gyuho](https://github.com/gyuho))
* Improvement - [Add context and user agent to EC2 requests](https://github.com/aws/amazon-vpc-cni-k8s/pull/979) (#979, [@mogren](https://github.com/mogren))
* Improvement - [Update limits for m6g, c6g and r6g](https://github.com/aws/amazon-vpc-cni-k8s/pull/996) (#996, [@mogren](https://github.com/mogren))

## v1.6.1
* Feature - [Support architecture targeted builds](https://github.com/aws/amazon-vpc-cni-k8s/pull/837) (#837, [@jahkeup](https://github.com/jahkeup))
* Feature - [Zap logger](https://github.com/aws/amazon-vpc-cni-k8s/pull/824) (#824, [@nithu0115](https://github.com/nithu0115))
* Improvement - [Run conformance test as part of PR/Release certification](https://github.com/aws/amazon-vpc-cni-k8s/pull/851) (#851, [@SaranBalaji90](https://github.com/SaranBalaji90))
* Improvement - [Use eks:cluster-name as clusterId](https://github.com/aws/amazon-vpc-cni-k8s/pull/856) (#856, [@groodt](https://github.com/groodt))
* Improvement - [Bump Calico to v3.13.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/857) (#857, [@lmm](https://github.com/lmm))
* Improvement - [Use go.mod version of mockgen](https://github.com/aws/amazon-vpc-cni-k8s/pull/863) (#863, [@anguslees](https://github.com/anguslees))
* Improvement - [Mock /proc/sys](https://github.com/aws/amazon-vpc-cni-k8s/pull/870) (#870, [@anguslees](https://github.com/anguslees))
* Improvement - [Replace debug script with updated script from EKS AMI](https://github.com/aws/amazon-vpc-cni-k8s/pull/864) (#864, [@mogren](https://github.com/mogren))
* Improvement - [Update cluster-proportional-autoscaler to 1.7.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/885) (#885, [@ricardochimal](https://github.com/ricardochimal))
* Improvement - [Remove unnecessary/incorrect ClusterRole resource](https://github.com/aws/amazon-vpc-cni-k8s/pull/883) (#883, [@anguslees](https://github.com/anguslees))
* Improvement - [Disable IPv6 RA and ICMP redirects](https://github.com/aws/amazon-vpc-cni-k8s/pull/897) (#897, [@anguslees](https://github.com/anguslees))
* Improvement - [scripts/lib/aws.sh: use "aws-k8s-tester" v1.0.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/900) (#900, [@gyuho](https://github.com/gyuho))
* Improvement - [Configure rp_filter based on env variable](https://github.com/aws/amazon-vpc-cni-k8s/pull/902) (#902, [@SaranBalaji90](https://github.com/SaranBalaji90))
* Improvement - [Less verbose logging](https://github.com/aws/amazon-vpc-cni-k8s/pull/908) (#908, [@mogren](https://github.com/mogren))
* Improvement - [Reduce number of calls to EC2 API](https://github.com/aws/amazon-vpc-cni-k8s/pull/909) (#909, [@mogren](https://github.com/mogren))
* Improvement - [Bump containernetworking dependencies](https://github.com/aws/amazon-vpc-cni-k8s/pull/916) (#916, [@mogren](https://github.com/mogren))
* Improvement - [Use -buildmode=pie for binaries](https://github.com/aws/amazon-vpc-cni-k8s/pull/919) (#919, [@mogren](https://github.com/mogren))
* Bug - [Add missing permissions in typha-cpha sa (Calico)](https://github.com/aws/amazon-vpc-cni-k8s/pull/892) (#892, [@marcincuber](https://github.com/marcincuber))
* Bug - [Fix logging to stdout](https://github.com/aws/amazon-vpc-cni-k8s/pull/904) (#904, [@mogren](https://github.com/mogren))
* Bug - [Ensure non-nil Attachment in getENIAttachmentID](https://github.com/aws/amazon-vpc-cni-k8s/pull/915) (#915, [@jaypipes](https://github.com/jaypipes))

## v1.6.0

* Feature - [Add fallback to fetch limits from EC2 API](https://github.com/aws/amazon-vpc-cni-k8s/pull/782) (#782, [@mogren](https://github.com/mogren))
* Feature - [Additional tags to ENI](https://github.com/aws/amazon-vpc-cni-k8s/pull/734) (#734, [@nithu0115](https://github.com/nithu0115))
* Feature - [Add support for a 'no manage' tag](https://github.com/aws/amazon-vpc-cni-k8s/pull/726) (#726, [@euank](https://github.com/euank))
* Feature - [Use CRI to obtain pod sandbox IDs instead of Kubernetes API](https://github.com/aws/amazon-vpc-cni-k8s/pull/714) (#714, [@drakedevel](https://github.com/drakedevel))
* Feature - [Add support for listening on unix socket for introspection endpoint](https://github.com/aws/amazon-vpc-cni-k8s/pull/713) (#713, [@adammw](https://github.com/adammw))
* Feature - [Add MTU to the plugin config](https://github.com/aws/amazon-vpc-cni-k8s/pull/676) (#676, [@mogren](https://github.com/mogren))
* Feature - [Clean up leaked ENIs on startup](https://github.com/aws/amazon-vpc-cni-k8s/pull/624) (#624, [@mogren](https://github.com/mogren))
* Feature - [Introduce a minimum target for ENI IPs](https://github.com/aws/amazon-vpc-cni-k8s/pull/612) (#612, [@asheldon](https://github.com/asheldon))
* Feature - [Allow peered VPC CIDRs to be excluded from SNAT](https://github.com/aws/amazon-vpc-cni-k8s/pull/520) (#520, @totahuanocotl, @rewiko, [@yorg1st](https://github.com/yorg1st))
* Feature - [Get container ID from kube rather than docker](https://github.com/aws/amazon-vpc-cni-k8s/pull/371) (#371, [@rudoi](https://github.com/rudoi))
* Improvement - [Make entrypoint script fail if any step fails](https://github.com/aws/amazon-vpc-cni-k8s/pull/839) (#839, [@drakedevel](https://github.com/drakedevel))
* Improvement - [Place binaries in cmd/ and packages in pkg/](https://github.com/aws/amazon-vpc-cni-k8s/pull/815) (#815, [@jaypipes](https://github.com/jaypipes))
* Improvement - [De-dupe calls to DescribeNetworkInterfaces](https://github.com/aws/amazon-vpc-cni-k8s/pull/808) (#808, [@jaypipes](https://github.com/jaypipes))
* Improvement - [Update RollingUpdate strategy to allow 10% unavailable](https://github.com/aws/amazon-vpc-cni-k8s/pull/805) (#805, [@gavinbunney](https://github.com/gavinbunney))
* Improvement - [Bump github.com/vishvananda/netlink version from 1.0.0 to 1.1.0](https://github.com/aws/amazon-vpc-cni-k8s/pull/801) (#802, [@ajayk](https://github.com/ajayk))
* Improvement - [Adding node affinity for Fargate](https://github.com/aws/amazon-vpc-cni-k8s/pull/792) (#792, [@nithu0115](https://github.com/nithu0115))
* Improvement - [Force ENI/IP reconciliation to delete from the datastore](https://github.com/aws/amazon-vpc-cni-k8s/pull/754) (#754, [@tatatodd](https://github.com/tatatodd))
* Improvement - [Use dockershim.sock for CRI](https://github.com/aws/amazon-vpc-cni-k8s/pull/751) (#751, [@mogren](https://github.com/mogren))
* Improvement - [Treating ErrUnknownPod from ipamd to be a noop and not returning error](https://github.com/aws/amazon-vpc-cni-k8s/pull/750) (#750, [@uruddarraju](https://github.com/uruddarraju))
* Improvement - [Copy CNI plugin and config in entrypoint not agent](https://github.com/aws/amazon-vpc-cni-k8s/pull/735) (#735, [@jaypipes](https://github.com/jaypipes))
* Improvement - [Adding m6g instance types](https://github.com/aws/amazon-vpc-cni-k8s/pull/742) (#742, Srini Ramabadran)
* Improvement - [Remove deprecated session.New method](https://github.com/aws/amazon-vpc-cni-k8s/pull/729) (#729, [@nithu0115](https://github.com/nithu0115))
* Improvement - [Scope watch on "pods" to only pods associated with the local node](https://github.com/aws/amazon-vpc-cni-k8s/pull/716) (#716, [@jacksontj](https://github.com/jacksontj))
* Improvement - [Update ENI limits to match documentation](https://github.com/aws/amazon-vpc-cni-k8s/pull/710) (#710, [@mogren](https://github.com/mogren))
* Improvement - [Reduce image layers and strip debug flags](https://github.com/aws/amazon-vpc-cni-k8s/pull/699) (#699, [@mogren](https://github.com/mogren))
* Improvement - [Add run-integration-tests.sh script](https://github.com/aws/amazon-vpc-cni-k8s/pull/698) (#698, [@nckturner](https://github.com/nckturner))
* Improvement - [Return the error from ipamd to plugin](https://github.com/aws/amazon-vpc-cni-k8s/pull/688) (#688, [@mogren](https://github.com/mogren))
* Improvement - [Bump aws-sdk-go to v1.23.13](https://github.com/aws/amazon-vpc-cni-k8s/pull/681) (#681, [@mogren](https://github.com/mogren))
* Improvement - [Add support for m5n/m5dn/r5n/r5dn instances](https://github.com/aws/amazon-vpc-cni-k8s/pull/657) (#657, [@Jeffwan](https://github.com/Jeffwan))
* Improvement - [Add IPs to the first ENI on startup](https://github.com/aws/amazon-vpc-cni-k8s/pull/648) (#648, [@mogren](https://github.com/mogren))
* Improvement - [Add shutdown listener](https://github.com/aws/amazon-vpc-cni-k8s/pull/645) (#645, [@mogren](https://github.com/mogren))
* Improvement - [Made timeouts exponential](https://github.com/aws/amazon-vpc-cni-k8s/pull/640) (#640, [@Zyqsempai](https://github.com/Zyqsempai))
* Improvement - [Remove vendor folder](https://github.com/aws/amazon-vpc-cni-k8s/pull/635) (#635, [@mogren](https://github.com/mogren))
* Improvement - [Update protobuf to v1.3.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/633) (#633, [@mogren](https://github.com/mogren))
* Improvement - [Reduce log level to Trace for the most common Debug lines](https://github.com/aws/amazon-vpc-cni-k8s/pull/631) (#631, [@mogren](https://github.com/mogren))
* Improvement - [Bump grpc version to v1.23.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/629) (#629, [@mogren](https://github.com/mogren))
* Improvement - [Add inCoolingPeriod for AddressInfo](https://github.com/aws/amazon-vpc-cni-k8s/pull/627) (#627, [@chendotjs](https://github.com/chendotjs))
* Improvement - [Added retryNbackoff for tagENI method](https://github.com/aws/amazon-vpc-cni-k8s/pull/626) (#626, [@nithu0115](https://github.com/nithu0115))
* Improvement - [Update backoff code from upstream and use when detaching ENIs](https://github.com/aws/amazon-vpc-cni-k8s/pull/623) (#623, [@mogren](https://github.com/mogren))
* Improvement - [Update kubeconfig lookup with eksctl clusters](https://github.com/aws/amazon-vpc-cni-k8s/pull/513) (#513, [@dkeightley](https://github.com/dkeightley))
* Improvement - [Fix introspection port in troubleshooting docs](https://github.com/aws/amazon-vpc-cni-k8s/pull/512) (#512, [@drakedevel](https://github.com/drakedevel))
* Bug fix - [Log security groups correctly](https://github.com/aws/amazon-vpc-cni-k8s/pull/646) (#646, [@mogren](https://github.com/mogren))
* Bug fix - [Fix WARM_ENI_TARGET=0](https://github.com/aws/amazon-vpc-cni-k8s/pull/587) (#587, [@mogren](https://github.com/mogren))

# v1.5.7

* Improvement - [New AL2 image with iptables-1.8.2](https://github.com/aws/amazon-vpc-cni-k8s/pull/894) ([@mogren](https://github.com/mogren))
* Improvement - [Enable the `-buildmode=pie` flag for the binaries](https://github.com/aws/amazon-vpc-cni-k8s/pull/894) ([@mogren](https://github.com/mogren))
* Improvement - [Disable IPv6 RA and ICMP redirects on host-side veth](https://github.com/aws/amazon-vpc-cni-k8s/pull/894) ([@anguslees](https://github.com/anguslees))

# v1.5.6

* arm64 preview custom build

# v1.5.5

* Bug fix - [Revert "Return delete success for pods that never got scheduled"](https://github.com/aws/amazon-vpc-cni-k8s/pull/672/commits/474479d7455f41c514ffcd58390a2a3ebae26de5) (#672, [@mogren](https://github.com/mogren))
* Improvement - [Add support for r5dn instance family](https://github.com/aws/amazon-vpc-cni-k8s/pull/656) (#656, [@mogren](https://github.com/mogren))
* Improvement - [Add support for m5n/m5dn/r5n instances](https://github.com/aws/amazon-vpc-cni-k8s/pull/657) (#657, [@Jeffwan](https://github.com/Jeffwan))
* Improvement - [Update cni-metrics-helper to v1.5.5](https://github.com/aws/amazon-vpc-cni-k8s/pull/672) (#672, [@mogren](https://github.com/mogren))
* Improvement - [Reduce image layers and strip debug flags](https://github.com/aws/amazon-vpc-cni-k8s/pull/699) (#699, [@mogren](https://github.com/mogren))

## v1.5.4

* Improvement - [Add support for g4dn instance family](https://github.com/aws/amazon-vpc-cni-k8s/pull/621) (#621, [@mogren](https://github.com/mogren))
* Improvement - [Set cniVersion in the config to 0.3.1 (required for Kubernetes 1.16)](https://github.com/aws/amazon-vpc-cni-k8s/pull/605) (#605, [@mogren](https://github.com/mogren))
* Bug fix - [Return delete success for pods that never got scheduled](https://github.com/aws/amazon-vpc-cni-k8s/commit/b0b2fc1be3cdb5cdde9ff4b13094488bf2c39d28) (#623, [@mogren](https://github.com/mogren))

## v1.5.3

* Bug fix - [Copy the binary and config after ipamd is ready](https://github.com/aws/amazon-vpc-cni-k8s/pull/576) (#576, [@mogren](https://github.com/mogren))
* Improvement - [Update Calico version to v3.8.1](https://github.com/aws/amazon-vpc-cni-k8s/pull/554) (#554, [@lmm](https://github.com/lmm))
* Improvement - [Add env var to override introspection bind address](https://github.com/aws/amazon-vpc-cni-k8s/pull/501) (#501, [@jacksontj](https://github.com/jacksontj))
* Improvement - [Remove unused env variable](https://github.com/aws/amazon-vpc-cni-k8s/pull/578) (#578, [@mogren](https://github.com/mogren))
* Improvement - [Exit early if MAC address doesn't match](https://github.com/aws/amazon-vpc-cni-k8s/pull/582) (#582, [@mogren](https://github.com/mogren))

## v1.5.2
* Bug fix - [Fix formatting flag](https://github.com/aws/amazon-vpc-cni-k8s/pull/521) (#521, [@uthark](https://github.com/uthark))
* Bug fix - [Fix formatting issue](https://github.com/aws/amazon-vpc-cni-k8s/pull/524) (#524, [@uthark](https://github.com/uthark))
* Bug fix - [Detach ENI before deleting](https://github.com/aws/amazon-vpc-cni-k8s/pull/538) (#538, [@uthark](https://github.com/uthark))
* Improvement - [Adding healthz endpoint to IPamD](https://github.com/aws/amazon-vpc-cni-k8s/pull/548) (#548, [@nithu0115](https://github.com/nithu0115))
* Improvement - [Adding new m5 and r5 instances](https://github.com/aws/amazon-vpc-cni-k8s/pull/518) (#518, [@mogren](https://github.com/mogren))
* Improvement - [t3a.small only have 2 ENIs](https://github.com/aws/amazon-vpc-cni-k8s/pull/543) (#543, [@mogren](https://github.com/mogren))
* Improvement - [Updating AWS Go SDK version](https://github.com/aws/amazon-vpc-cni-k8s/pull/549) (#549, Nordlund, Eric)
* Improvement - [Reduce the wait time when checking for pods without IPs](https://github.com/aws/amazon-vpc-cni-k8s/pull/552) (#552, [@mogren](https://github.com/mogren))
* Improvement - [Update start script to wait for ipamd health](https://github.com/aws/amazon-vpc-cni-k8s/pull/472) (#552, [@mogren](https://github.com/mogren))
* Improvement - [Hide health check output](https://github.com/aws/amazon-vpc-cni-k8s/pull/569) (#569, [@mogren](https://github.com/mogren))
* Improvement - [Support c5.12xlarge and c5.24xlarge](https://github.com/aws/amazon-vpc-cni-k8s/pull/510) (#510, [@mogren](https://github.com/mogren))

## v1.5.1

* Bug fix - [Ignore namespace for custom eniconfig watch](https://github.com/aws/amazon-vpc-cni-k8s/pull/561) (#561, [@mogren](https://github.com/mogren))

## v1.5.0

* Bug fix - [Fix spelling on annotation](https://github.com/aws/amazon-vpc-cni-k8s/pull/482) (#482, [@forsberg](https://github.com/forsberg))
* Bug fix - [Avoid using force detach of ENIs](https://github.com/aws/amazon-vpc-cni-k8s/pull/458) (#458, [@mogren](https://github.com/mogren))
* Bug fix - [Flush logs before exiting](https://github.com/aws/amazon-vpc-cni-k8s/pull/451) (#451, [@venkatesh-eb](https://github.com/venkatesh-eb))
* Improvement - [Add IPs to existing ENIs first](https://github.com/aws/amazon-vpc-cni-k8s/pull/487) (#487, [@mogren](https://github.com/mogren))
* Improvement - [Added error handling for GetENIipLimit](https://github.com/aws/amazon-vpc-cni-k8s/pull/484) (#484, [@Zyqsempai](https://github.com/Zyqsempai))
* Improvement - [Moved all GetEnv's calls to init step](https://github.com/aws/amazon-vpc-cni-k8s/pull/445) (#445, [@Zyqsempai](https://github.com/Zyqsempai))
* Improvement - [On start up, wait for pods with no IP](https://github.com/aws/amazon-vpc-cni-k8s/pull/480) (#480, [@mogren](https://github.com/mogren))
* Improvement - [Don't modify maxENI](https://github.com/aws/amazon-vpc-cni-k8s/pull/472) (#472, [@nckturner](https://github.com/nckturner))
* Improvement - [Improve WARM_IP_TARGET handling](https://github.com/aws/amazon-vpc-cni-k8s/pull/461) (#461, [@nckturner](https://github.com/nckturner))
* Improvement - [Update logging format to align messages](https://github.com/aws/amazon-vpc-cni-k8s/pull/473) (#473, [@mogren](https://github.com/mogren))
* Improvement - [Added -W (wait for xlock's) flag to iptables commands](https://github.com/aws/amazon-vpc-cni-k8s/pull/439) (#439, [@Zyqsempai](https://github.com/Zyqsempai))
* Improvement - [Remove error message from Prometheus labels](https://github.com/aws/amazon-vpc-cni-k8s/pull/467) (#467, [@bboreham](https://github.com/bboreham))
* Improvement - [Update instance types](https://github.com/aws/amazon-vpc-cni-k8s/pull/459) (#459, [@mogren](https://github.com/mogren))

## v1.4.1

* Feature - [Add flag to disable metrics and introspection](https://github.com/aws/amazon-vpc-cni-k8s/pull/436) (#436, [@mogren](https://github.com/mogren))
* Bug fix - [Adding additional CRD for Calico that was missing](https://github.com/aws/amazon-vpc-cni-k8s/pull/410) (#410, [@wmorgan6796](https://github.com/wmorgan6796))
* Improvement - [Update CNI metrics](https://github.com/aws/amazon-vpc-cni-k8s/pull/413) (#413, [@mogren](https://github.com/mogren))

## v1.4.0

* Feature - [Add an environment variable to limit the number of ENIs](https://github.com/aws/amazon-vpc-cni-k8s/pull/251) (#251, [@pdbogen](https://github.com/pdbogen))
    - Makes it possible to limit how many ENIs that are allocated per node.
* Feature - [Randomize outgoing port for connections in the SNAT iptables rule](https://github.com/aws/amazon-vpc-cni-k8s/pull/246) (#246, [@taylorb-syd](https://github.com/taylorb-syd))
    - To avoid a race condition when using SNAT, select ports randomly instead of sequentially.
* Feature - [ENIConfig set by custom annotation or label names](https://github.com/aws/amazon-vpc-cni-k8s/pull/280) (#280, [@etopeter](https://github.com/etopeter))
    - Enables users to set a custom annotation or label key to define ENIConfig name.
* Improvement - [Update Calico to 3.3.6](https://github.com/aws/amazon-vpc-cni-k8s/pull/368) (#368, [@2ffs2nns](https://github.com/2ffs2nns))
* Improvement - [Add new instance types](https://github.com/aws/amazon-vpc-cni-k8s/pull/366) (#366, [@mogren](https://github.com/mogren))
    - Adds m5ad and r5ad families.
* Improvement - [Actually enable prometheus metrics](https://github.com/aws/amazon-vpc-cni-k8s/pull/361) (#361, [@mogren](https://github.com/mogren))
* Improvement - [Retry LinkByMac when link not found](https://github.com/aws/amazon-vpc-cni-k8s/pull/360) (#360, [@peterbroadhurst](https://github.com/peterbroadhurst))
    - Sometimes it takes a few seconds for a new ENI to be available, so we retry 5 times.
* Improvement - [Run `yum clean all` to reduce image size](https://github.com/aws/amazon-vpc-cni-k8s/pull/351) (#351, [@mogren](https://github.com/mogren))
* Improvement - [Renaming Prometheus metrics with "awscni_" prefix](https://github.com/aws/amazon-vpc-cni-k8s/pull/348) (#348, [@max-rocket-internet](https://github.com/max-rocket-internet))
* Improvement - [Allow configuring docker image when running make](https://github.com/aws/amazon-vpc-cni-k8s/pull/178) (#178, [@mikkeloscar](https://github.com/mikkeloscar))
* Improvement - [Add support for stdout logging](https://github.com/aws/amazon-vpc-cni-k8s/pull/342) (#342, [@rudoi](https://github.com/rudoi))
    - Adds the environment variable `AWS_VPC_K8S_CNI_LOG_FILE` that can be set to `stdout` or a file path.
* Improvement - [Some cleanups related to #234](https://github.com/aws/amazon-vpc-cni-k8s/pull/244) (#244, [@mogren](https://github.com/mogren))
* Improvement - [Use apps/v1 for DaemonSet](https://github.com/aws/amazon-vpc-cni-k8s/pull/341) (#341, [@errordeveloper](https://github.com/errordeveloper))
* Improvement - [Clean up aws-cni-support.sh and update the documentation](https://github.com/aws/amazon-vpc-cni-k8s/pull/320) (#320, [@mogren](https://github.com/mogren))
* Improvement - [Fix tiny typo in log message](https://github.com/aws/amazon-vpc-cni-k8s/pull/324) (#323, #324, [@ankon](https://github.com/ankon))
* Improvement - [Collect rp_filter from all network interface in aws-cni-support.sh](https://github.com/aws/amazon-vpc-cni-k8s/pull/338) (#338, [@nak3](https://github.com/nak3))
* Improvement - [Use device number 0 for primary device in unit test](https://github.com/aws/amazon-vpc-cni-k8s/pull/247) (#247, [@nak3](https://github.com/nak3))
* Improvement - [Collect iptables -nvL -t mangle in support script](https://github.com/aws/amazon-vpc-cni-k8s/pull/304) (#304, [@nak3](https://github.com/nak3))
* Improvement - [Return the err from f.Close()](https://github.com/aws/amazon-vpc-cni-k8s/pull/249) (#249, [@mogren](https://github.com/mogren))
* Improvement - [Explicitly set the IP on secondary ENIs](https://github.com/aws/amazon-vpc-cni-k8s/pull/271) (#271, [@ewbankkit](https://github.com/ewbankkit))
    - Fixes IP bug on older kernels.
* Improvement - [Update instance ENI and IP mapping table](https://github.com/aws/amazon-vpc-cni-k8s/pull/275) (#275, [@hmizuma](https://github.com/hmizuma))
    - Adds a1 and c5n instances. (Already included in v1.3.2)
* Improvement - [Add ENI entries for p3dn.24xlarge instance](https://github.com/aws/amazon-vpc-cni-k8s/pull/274) (#274, [@hmizuma](https://github.com/hmizuma))
    - p3dn.24xlarge was already included in v1.3.2
* Improvement - [Use InClusterConfig when CreateKubeClient() was called without args](https://github.com/aws/amazon-vpc-cni-k8s/pull/293) (#293, [@nak3](https://github.com/nak3))
* Improvement - [Expose configuration variables via ipamD to make it debug friendly](https://github.com/aws/amazon-vpc-cni-k8s/pull/287) (#287, [@nak3](https://github.com/nak3))
* Improvement - [Allow cross compile on different platform ](https://github.com/aws/amazon-vpc-cni-k8s/pull/292) (#292, [@nak3](https://github.com/nak3))
* Improvement - [Add changes to support multiple platform build](https://github.com/aws/amazon-vpc-cni-k8s/pull/286) (#286, [@mbartsch](https://github.com/mbartsch))
    - arm64 build support
* Improvement - [Improve setup advice in README around ENI / IP ](https://github.com/aws/amazon-vpc-cni-k8s/pull/276) (#276 [@sftim](https://github.com/sftim))
* Improvement - [Use `unix.RT_TABLE_MAIN` for main routing table number](https://github.com/aws/amazon-vpc-cni-k8s/pull/269) (#269, [@nak3](https://github.com/nak3))
* Improvement - [Detect if mockgen and goimports are in the path](https://github.com/aws/amazon-vpc-cni-k8s/pull/278) (#278, [@nak3](https://github.com/nak3))
* Improvement - [Increment IP address safely](https://github.com/aws/amazon-vpc-cni-k8s/pull/258) (#258, [@nak3](https://github.com/nak3))
    - Calculate the gateway IP in a safe way.
* Improvement - [Remove unused options from rpc.proto](https://github.com/aws/amazon-vpc-cni-k8s/pull/252) (#252, [@nak3](https://github.com/nak3))
* Improvement - [Add missing unit tests execution to Makefile](https://github.com/aws/amazon-vpc-cni-k8s/pull/253) (#253, [@nak3](https://github.com/nak3))
* Improvement - [Bump TravisCI to use 1.11](https://github.com/aws/amazon-vpc-cni-k8s/pull/243) (#243, [@mogren](https://github.com/mogren))
* Bug fix - [Fix typos in json types for ENIConfig](https://github.com/aws/amazon-vpc-cni-k8s/pull/393) (#393, [@tiffanyfay](https://github.com/tiffanyfay))
* Bug fix - [Avoid unbound variable error in aws-cni-support.sh](https://github.com/aws/amazon-vpc-cni-k8s/pull/382) (#382, [@StevenACoffman](https://github.com/StevenACoffman))
* Bug fix - [Output CIDR in correct format](https://github.com/aws/amazon-vpc-cni-k8s/pull/267) (#267, [@nak3](https://github.com/nak3))
* Bug fix - [Use replace when adding host route](https://github.com/aws/amazon-vpc-cni-k8s/pull/367) (#367, [@mogren](https://github.com/mogren))
* Bug fix - [Update k8sapi to use operator-framework inClusterConfig](https://github.com/aws/amazon-vpc-cni-k8s/pull/364) (#364, [@tiffanyfay](https://github.com/tiffanyfay))
    - If the environment variables are missing, fall back to DNS lookup.
* Bug fix - [Set mainENIRule mask](https://github.com/aws/amazon-vpc-cni-k8s/pull/340) (#340, [@tustvold](https://github.com/tustvold))
    - In order to match the connmark correctly, we need to mask it out when checking.
* Bug fix - [Use primary interface to add iptables for connmark entry](https://github.com/aws/amazon-vpc-cni-k8s/pull/305) (#305, [@nak3](https://github.com/nak3))
* Bug fix - [Stop wrapping and returning nil](https://github.com/aws/amazon-vpc-cni-k8s/pull/245) (#245, [@nak3](https://github.com/nak3))
* Bug fix - [Fix return path of NodePort traffic when using Calico network policy](https://github.com/aws/amazon-vpc-cni-k8s/pull/263) (#263, [@ikatson](https://github.com/ikatson))
* Bug fix - [Remove scope: Cluster from spec.names](https://github.com/aws/amazon-vpc-cni-k8s/pull/199) (#199, [@rickardrosen](https://github.com/rickardrosen))
* Bug fix - [Remove unneeded spec entry in v1.3 manifest](https://github.com/aws/amazon-vpc-cni-k8s/pull/262) (#262, [@hmizuma](https://github.com/hmizuma))
* Bug fix - [Add formatter to errors.Wrapf in driver](https://github.com/aws/amazon-vpc-cni-k8s/pull/241) (#241, [@nak3](https://github.com/nak3))

## v1.3.3

* Feature - [Add ENI entries for a1 and c5n instance families](https://github.com/aws/amazon-vpc-cni-k8s/pull/349)

## v1.3.2

* Bug fix - [Fix max pods for p3dn.24xlarge](https://github.com/aws/amazon-vpc-cni-k8s/pull/312)
* Bug fix - [Bump CNI to latest 1.3 version](https://github.com/aws/amazon-vpc-cni-k8s/pull/333)

## v1.3.1

* Feature - [Add ENI entries for p3dn.24xlarge](https://github.com/aws/amazon-vpc-cni-k8s/pull/295)
* Bug fix - [Restrict p3dn.24xlarge to 31 IPs/ENI](https://github.com/aws/amazon-vpc-cni-k8s/pull/300)

## v1.3.0

* Feature - [Add logic to handle multiple VPC CIDRs](https://github.com/aws/amazon-vpc-cni-k8s/pull/234)
* Improvement - [Update instance types](https://github.com/aws/amazon-vpc-cni-k8s/pull/229)
* Improvement - [Add retry for plumbing route entry](https://github.com/aws/amazon-vpc-cni-k8s/pull/223)
* Improvement - [Update vpc_ip_resource_limit.go](https://github.com/aws/amazon-vpc-cni-k8s/pull/221)
* Improvement - [Add support for g3s.xlarge machines](https://github.com/aws/amazon-vpc-cni-k8s/pull/218)
* Improvement - [Fixing t3.xl and t3.2xl eni numbers](https://github.com/aws/amazon-vpc-cni-k8s/pull/197)
* Improvement - [Configure MTU of ENI and veths to 9001](https://github.com/aws/amazon-vpc-cni-k8s/pull/210)
* Bug fix - [Update containerPort in the spec](https://github.com/aws/amazon-vpc-cni-k8s/pull/207)
* Bug fix - [cleanup the host route when perform CNI delete](https://github.com/aws/amazon-vpc-cni-k8s/pull/228)

## 1.2.1

* Bug fix - [Add missing calico.yaml to 1.2](https://github.com/aws/amazon-vpc-cni-k8s)
* Bug fix - [Do not watch eniconfig CRD if cni is not configured to use pod config](https://github.com/aws/amazon-vpc-cni-k8s/pull/192)
* Bug fix - [Fixed typo in aws-k8s-cni.yaml](https://github.com/aws/amazon-vpc-cni-k8s/pull/185)
* Bug fix - [Add logic to dynamically discover primary interface name](https://github.com/aws/amazon-vpc-cni-k8s/pull/196)

## 1.2.0

* Feature - Add hostPort support [#153](https://github.com/aws/amazon-vpc-cni-k8s/pull/153)
* Feature - Add a configuration knob to allow Pod to use different VPC SecurityGroups and Subnet [#165](https://github.com/aws/amazon-vpc-cni-k8s/pull/165)
* Feature - Fix return path of NodePort traffic [#130](https://github.com/aws/amazon-vpc-cni-k8s/pull/130)
* Improvement - Add more error messages during initialization [#174](https://github.com/aws/amazon-vpc-cni-k8s/pull/174)
* Improvement - Check to make it is a Pod object [#170](https://github.com/aws/amazon-vpc-cni-k8s/pull/170)
* Improvement - Maintain the right number of ENIs and its IP addresses in WARM-IP pool [#169](https://github.com/aws/amazon-vpc-cni-k8s/pull/169)
* Improvement - Add support for more instance types: r5, r5d, z1d, t3 [#145](https://github.com/aws/amazon-vpc-cni-k8s/pull/145)

## 1.1.0

* Feature - Versioning with git SHA [#106](https://github.com/aws/amazon-vpc-cni-k8s/pull/106)
* Feature - Ability to configure secondary IP preallocation (https://github.com/aws/amazon-vpc-cni-k8s/pull/125)
* Feature - Allow pods communicate with outside VPC without NAT[#81](https://github.com/aws/amazon-vpc-cni-k8s/pull/81)
* Improvement - Added travis CI support [#116](https://github.com/aws/amazon-vpc-cni-k8s/pull/116), [#117](https://github.com/aws/amazon-vpc-cni-k8s/pull/117), [#118](https://github.com/aws/amazon-vpc-cni-k8s/pull/118)
* Improvement - Modify toleration to make aws-node schedule-able on all nodes [#128](https://github.com/aws/amazon-vpc-cni-k8s/pull/128)
* Improvement - Move from TagResources to CreateTags for ENI Tagging [#129](https://github.com/aws/amazon-vpc-cni-k8s/pull/129)
* Improvement - Updated troubleshooting guidelines
* Bug Fix - Release IP to datastore upon failure [#127](https://github.com/aws/amazon-vpc-cni-k8s/pull/127)

## 1.0.0

Initial release of **amazon-vpc-cni-k8s**  a cni plugin for use with Kubernetes that uses ENIs and secondary ip addresses.

See the [README](README.md) for additional information.
