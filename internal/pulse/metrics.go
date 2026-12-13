package pulse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/kubernetes"
)

// maxMetricsBody bounds the metrics response (a node entry is a few hundred
// bytes; 8 MiB covers tens of thousands of nodes).
const maxMetricsBody = 8 << 20

// MetricsAPIUsage returns a reader for Options.NodeUsage that lists the node
// metrics (metrics.k8s.io/v1beta1, served by the metrics server through the
// API server). It needs list on nodes in that API group and no network
// access beyond the API server.
func MetricsAPIUsage(cs kubernetes.Interface) func(context.Context) (map[string]NodeUsage, error) {
	return func(ctx context.Context) (map[string]NodeUsage, error) {
		rc := cs.Discovery().RESTClient()
		if rc == nil {
			return nil, errors.New("no REST client")
		}
		stream, err := rc.Get().AbsPath("/apis/metrics.k8s.io/v1beta1/nodes").SetHeader("Accept", "application/json").Stream(ctx)
		if err != nil {
			return nil, err
		}
		defer stream.Close()
		body, err := io.ReadAll(io.LimitReader(stream, maxMetricsBody+1))
		if err != nil {
			return nil, err
		}
		if len(body) > maxMetricsBody {
			return nil, fmt.Errorf("node metrics response exceeds %d bytes", maxMetricsBody)
		}
		return parseNodeMetrics(body)
	}
}

// parseNodeMetrics reads a NodeMetricsList. Entries without a name or with a
// quantity that does not parse are skipped: one odd node must not hide the rest.
func parseNodeMetrics(body []byte) (map[string]NodeUsage, error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Usage struct {
				CPU    string `json:"cpu"`
				Memory string `json:"memory"`
			} `json:"usage"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("node metrics: %w", err)
	}
	out := make(map[string]NodeUsage, len(list.Items))
	for _, item := range list.Items {
		cpu, errCPU := resource.ParseQuantity(item.Usage.CPU)
		mem, errMem := resource.ParseQuantity(item.Usage.Memory)
		if item.Metadata.Name == "" || errCPU != nil || errMem != nil {
			continue
		}
		out[item.Metadata.Name] = NodeUsage{CPUMilli: cpu.MilliValue(), Memory: mem.Value()}
	}
	return out, nil
}
