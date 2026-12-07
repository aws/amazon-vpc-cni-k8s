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
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"gopkg.in/yaml.v2"
)

// nodeConfigParts parses user data the same way nodeadm does and returns each NodeConfig part.
func nodeConfigParts(t *testing.T, userData string) []map[interface{}]interface{} {
	t.Helper()
	msg, err := mail.ReadMessage(strings.NewReader(userData))
	if err != nil {
		t.Fatalf("user data is not a MIME message: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		t.Fatalf("user data is not multipart: %q, %v", mediaType, err)
	}
	var configs []map[interface{}]interface{}
	reader := multipart.NewReader(msg.Body, params["boundary"])
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("failed to read MIME part: %v", err)
		}
		if part.Header.Get("Content-Type") != "application/node.eks.aws" {
			continue
		}
		raw, err := io.ReadAll(part)
		if err != nil {
			t.Fatalf("failed to read NodeConfig part: %v", err)
		}
		cfg := map[interface{}]interface{}{}
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			t.Fatalf("NodeConfig part is not YAML: %v\n%s", err, raw)
		}
		configs = append(configs, cfg)
	}
	return configs
}

func lookup(cfg map[interface{}]interface{}, path string) interface{} {
	var cur interface{} = cfg
	for _, key := range strings.Split(path, ".") {
		m, ok := cur.(map[interface{}]interface{})
		if !ok {
			return nil
		}
		cur = m[key]
	}
	return cur
}

func TestSelfManagedNodeUserData(t *testing.T) {
	cluster := nodeConfigCluster{
		Name:                 "cni-test",
		APIServerEndpoint:    "https://EXAMPLE.gr7.us-west-2.eks.amazonaws.com",
		CertificateAuthority: "LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0t",
		CIDR:                 "10.100.0.0/16",
	}
	labels := "--node-labels=test-label-key=test-label-val"

	tests := []struct {
		name        string
		maxPods     int
		wantMaxPods interface{}
	}{
		{name: "instance type default max pods", maxPods: 0, wantMaxPods: nil},
		{name: "custom networking max pods", maxPods: 20, wantMaxPods: 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userData, err := selfManagedNodeUserData(cluster, labels, tt.maxPods)
			if err != nil {
				t.Fatalf("selfManagedNodeUserData returned error: %v", err)
			}
			configs := nodeConfigParts(t, userData)
			if len(configs) != 1 {
				t.Fatalf("want 1 NodeConfig part, got %d:\n%s", len(configs), userData)
			}
			cfg := configs[0]
			checks := map[string]interface{}{
				"apiVersion":                        "node.eks.aws/v1alpha1",
				"kind":                              "NodeConfig",
				"spec.cluster.name":                 cluster.Name,
				"spec.cluster.apiServerEndpoint":    cluster.APIServerEndpoint,
				"spec.cluster.certificateAuthority": cluster.CertificateAuthority,
				"spec.cluster.cidr":                 cluster.CIDR,
				"spec.kubelet.config.maxPods":       tt.wantMaxPods,
			}
			for path, want := range checks {
				if got := lookup(cfg, path); !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %#v, want %#v", path, got, want)
				}
			}
			flags := lookup(cfg, "spec.kubelet.flags")
			if !reflect.DeepEqual(flags, []interface{}{labels}) {
				t.Errorf("spec.kubelet.flags = %#v, want [%q]", flags, labels)
			}
			if strings.Contains(userData, "bootstrap.sh") {
				t.Errorf("user data still calls bootstrap.sh:\n%s", userData)
			}
		})
	}
}

func TestServiceCIDR(t *testing.T) {
	tests := []struct {
		name string
		cfg  *ekstypes.KubernetesNetworkConfigResponse
		want string
	}{
		{name: "nil config", cfg: nil, want: ""},
		{name: "ipv4", cfg: &ekstypes.KubernetesNetworkConfigResponse{ServiceIpv4Cidr: aws.String("10.100.0.0/16")}, want: "10.100.0.0/16"},
		{name: "ipv6", cfg: &ekstypes.KubernetesNetworkConfigResponse{
			ServiceIpv4Cidr: aws.String("10.100.0.0/16"),
			ServiceIpv6Cidr: aws.String("fd30:1c53:5f8a::/108"),
		}, want: "fd30:1c53:5f8a::/108"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := serviceCIDR(tt.cfg); got != tt.want {
				t.Errorf("serviceCIDR() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNodeImageIdSSMParamIsAL2023(t *testing.T) {
	want := "/aws/service/eks/optimized-ami/1.37/amazon-linux-2023/x86_64/standard/recommended/image_id"
	if got := fmt.Sprintf(NodeImageIdSSMParam, "1.37"); got != want {
		t.Errorf("NodeImageIdSSMParam = %q, want %q", got, want)
	}
}
