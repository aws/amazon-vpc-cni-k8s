# Proposal: Per-pod flow offload (nftables flowtable) for the Amazon VPC CNI

**Status:** Proposal with an initial implementation (`pkg/flowoffload`, wired into ipamd). The results below were
measured with the change applied to v1.23.4.

## Summary

Pods that opt in with an annotation get the kernel's software flow offload (`nf_flow_table`). Once one of their TCP
connections is established, its packets are looked up at netdev ingress and sent straight to the cached output
device. They skip host routing, the netfilter PREROUTING/FORWARD/POSTROUTING hooks and the per-packet conntrack
lookup. Pods that don't opt in are unaffected. A node with no opted-in pod has no extra hooks.

On a packet-rate-bound request/response benchmark (m8g.16xlarge, AL2023 kernel 6.12, stock settings), an opted-in
pod used 15% less CPU per packet than a plain pod (3.37 vs 3.96 µs). That's on par with host networking (3.44 µs).

## Motivation

Every packet on the VPC CNI pod datapath goes through the node's routing, policy routing, netfilter and conntrack
before it crosses the veth. We measured that host path at about 0.8–1.0 µs per packet; the veth crossing itself costs
under 40 ns. Bulk traffic barely notices. Services with high packet rates do, because they pay it on nearly every
packet: small requests and responses, such as key-value stores, caches and RPC fan-out. They need noticeably more CPU
per request in a pod than on host networking.

## User experience

```yaml
metadata:
  annotations:
    vpc.amazonaws.com/flow-offload: "enabled"   # "true" also accepted
```

- The annotation is read once per pod sandbox. A change takes effect when the pod is recreated (for Deployments and
  StatefulSets, a rollout).
- IPv4 TCP only. Security Groups for Pods (branch ENI) pods ignore the annotation.
- There is no node flag or namespace allowlist yet (see Security and the open questions).

## Design

### Data plane

ipamd keeps one table per node, which exists only while at least one pod is offloaded:

```
table inet aws-cni-flowoffload {
  set pods-v4 { type ipv4_addr; }   # opted-in pod IPs; comment: "<container ID> <host veth>"
  set ifaces  { type ifname; }      # ENIs ipamd set up + host veths of opted-in pods
  flowtable ft { hook ingress priority filter; devices = { <ENIs>, <opted-in veths> }; }
  chain forward {
    type filter hook forward priority 2147483647; policy accept;   # last FORWARD hook
    meta nfproto ipv4 iifname @ifaces oifname @ifaces jump offload-pods
  }
  chain offload-pods {
    ip saddr @pods-v4 meta l4proto tcp ct state established counter flow add @ft
    ip daddr @pods-v4 meta l4proto tcp ct state established counter flow add @ft
  }
}
```

- **Two gates.** A flow is offloaded only if one endpoint is an opted-in pod IP and both interfaces are in `ifaces`.
  The kernel doesn't check flowtable device membership when it adds a flow, so without the interface gate a
  same-node peer that didn't opt in would be offloaded too.
- **Last FORWARD priority.** A packet that any other FORWARD hook drops never reaches `flow add`. The chain never
  changes a verdict.
- **Cost for other pods.** On a node with an offloaded pod, pods that didn't opt in pay about 200 ns per packet (the
  ingress hook on the ENIs plus the gate). On other nodes they pay nothing.
- Programmed with `github.com/google/nftables`, already a dependency. No `nft` binary is needed.

### Control plane (ipamd)

- **The CNI path never waits on flow offload and never fails because of it.** `AddNetwork` queues an ADD event
  (namespace, name, UID, container ID, IP). `DelNetwork` queues a DEL as soon as it releases each IP. A background
  loop does all nftables, netlink and Kubernetes API work.
- **Programming.** For each pending pod, the loop:
  - reads the pod through ipamd's client (its node-scoped cache when available);
  - uses the annotation only if the pod object's UID matches the ADD's (`AddNetworkRequest` gains `K8S_POD_UID`,
    field 10);
  - waits for the host veth, found through the pod's /32 route;
  - re-checks in the datastore that the container still owns the IP;
  - programs the IP and veth in one transaction.

  The table is created for the first offloaded pod on the node and deleted with the last one. A pod that isn't ready
  is retried for up to 2 minutes.
- **Ownership.** Each set element records its container ID and veth, so ownership survives an ipamd restart without
  a checkpoint. A DEL removes only the entry its container owns. A late ADD for an IP that now has another owner is
  ignored.
- **Reconcile, every 30 s, only on nodes with offloaded pods.**
  - Adopts kernel entries whose sandbox still owns the IP, and removes the rest.
  - Repairs a drifted layout.
  - Registers ENIs and prunes `ifaces`.

  A table ipamd can't take over is deleted, retrying until it's gone.
- **Failures leave pods on the normal datapath.**
  - On a kernel without `NF_FLOW_TABLE_INET`, table creation fails and is retried with backoff (up to 5 min).
  - Library panics are recovered. A failed change is treated as possibly applied, so no table is left without pods.
- No IMDS calls, no datastore change and no new RBAC.

## Compatibility (verified)

| Area | Result |
|---|---|
| kube-proxy, iptables and nftables modes: ClusterIP, NodePort (Local and Cluster) to a pod on a secondary ENI, hairpin | Offloaded; replies leave the right ENI |
| VPC CNI SNAT, custom networking, prefix delegation, multi-NIC, NLB IP and instance targets | Offloaded |
| NetworkPolicy via the network policy agent (standard and strict mode) or chained Cilium (Kubernetes NetworkPolicy, CiliumNetworkPolicy, L7) | Opted-in pods behave exactly like plain pods |
| Idle connections (no TCP keepalive), up to 30 min, on every path above including SNAT egress | Resume normally on AL2023 6.12 |
| AL2023 and Bottlerocket (6.12); IPv6 clusters | Works; on IPv6, flow offload disables itself |
| AL2 (kernel 5.10) | Not supported (limitation 7) |
| kube-proxy IPVS mode | Not recommended: every Service change alters routes (limitation 1) |

## Limitations

1. **Route changes on the node interrupt the fast path.** Any IPv4 route or rule change on the node (a pod starting
   or stopping, an ENI attaching) invalidates every offloaded flow on that node. Each connection then takes a few
   slow-path packets until it's offloaded again (no errors or drops in testing). With 100k connections and one pod
   event every 5 s, the CPU saving fell from 21% to 18%. Best for low-churn node pools.
2. **Netfilter only sees a connection's first packets.** After offload, a connection's packets skip FORWARD and
   POSTROUTING. So rules that act inside an established connection don't apply to opted-in pods:
   - string matching;
   - NFQUEUE IDS/IPS;
   - blocklists that cut live sessions;
   - LOG/NFLOG;
   - quotas.

   Stateful firewalls and eBPF-based NetworkPolicy aren't affected. Any fast path that skips netfilter, such as eBPF
   host routing, behaves the same way.
3. **Looser TCP tracking, and no help with connection setup.** Offloaded packets get no TCP window validation. About
   5 packets per connection take the slow path.
4. **TCP autocorking can add latency.** This affects services that write one response in several small writes. As
   with host networking, a sent packet stays charged to its socket until the NIC reports it transmitted, so autocorking
   holds the next small write (about +45 µs at p50 in our test). Workloads can set `net.ipv4.tcp_autocorking=0` in
   the pod; the CNI doesn't change it.
5. **Downgrade.** A version without this change leaves the table in place. Delete it
   (`nft delete table inet aws-cni-flowoffload`) or replace the node.
6. **ipamd restarts** caused one short latency spike (2–17 ms) on offloaded connections in testing, with no errors.
7. **AL2 (kernel 5.10) isn't supported.** When an offloaded connection idles for more than 30 s it leaves the fast
   path, and 5.10 cuts its conntrack timeout to 120 s (6.12 restores the normal established timeout). After about
   150 s idle the entry is gone and the next packet is NATed afresh, so idle connections through a ClusterIP or
   NodePort are reset and SNAT egress connections hang. Direct pod-IP connections and clients with TCP keepalive
   under 30 s aren't affected.
8. **Not in the initial implementation:**
   - an admin gate;
   - metrics and events (decisions are logged in `ipamd.log`);
   - pods pending when ipamd restarts: they stay on the normal datapath.

## Security

- Opting in lets a pod's established flows skip node-level netfilter rules, and anyone who can create a pod can set
  the annotation. Deploy only where that's acceptable. A GA version should be admin-gated: a node flag defaulting to
  off, an optional namespace allowlist, and an admission policy for the annotation.
- No new listening sockets or credentials. All programming is local netlink.

## Measurements

Stock settings, m8g.16xlarge, 150k requests/s over 256 connections, mean of 3 runs, 0 errors:

| Datapath | CPU/packet | vs. host network |
|---|---|---|
| Host network | 3.44 µs | – |
| Plain pod | 3.96 µs | +15.2% |
| **Opted-in pod** | **3.37 µs** | **−2.1%** |

With autocorking off in the pod, the opted-in pod measured 3.02 µs per packet (12% below host networking).

At 100k concurrent connections (150k req/s, 3 alternating reps):

| Pod churn on the node | Plain pod | Opted-in pod | Saving |
|---|---|---|---|
| None | 4.24 cores | 3.35 cores | 21% |
| One pod event every 5 s | 4.27 cores | 3.51 cores | 18% |

## Alternatives considered

- **eBPF host routing** (`bpf_redirect_peer` / `bpf_redirect_neigh`) inside the VPC CNI. A prototype matched the
  flowtable's CPU. It needs Service NAT handling, though, and policy would have to move into the fast path, so it's
  much larger work.
- **A node-wide flowtable without per-pod opt-in.** Simpler, but it changes netfilter semantics for every pod.

## Open questions

1. Annotation name: `vpc.amazonaws.com/flow-offload`, or a `networking.k8s.aws/` prefix?
2. Should the first release ship behind a node flag (default off) and a namespace allowlist?
3. Should an annotation the node can't honor be ignored (current behavior) or rejected, and should it emit an event?
4. Should the flowtable `counter` flag be enabled to keep conntrack accounting?
5. Later phases: UDP, IPv6 and Security Groups for Pods.
6. Should we propose an upstream kernel change that refreshes flows on a route change instead of tearing them down?
