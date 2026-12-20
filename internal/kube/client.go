// Package kube builds the Kubernetes client used by the agent.
package kube

import (
	"fmt"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// NewClientset returns a Kubernetes clientset. If kubeconfig is non-empty it
// is used, otherwise the in-cluster config is assumed.
func NewClientset(kubeconfig string) (kubernetes.Interface, error) {
	cfg, err := restConfig(kubeconfig)
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(cfg)
}

// NewDynamicClient returns a dynamic client from the same configuration as
// NewClientset (kubeconfig if non-empty, otherwise in-cluster).
func NewDynamicClient(kubeconfig string) (dynamic.Interface, error) {
	cfg, err := restConfig(kubeconfig)
	if err != nil {
		return nil, err
	}
	return dynamic.NewForConfig(cfg)
}

// RESTConfig returns the connection configuration of NewClientset (kubeconfig
// if non-empty, otherwise in-cluster), for callers that need more than a
// client, such as the cluster CA.
func RESTConfig(kubeconfig string) (*rest.Config, error) { return restConfig(kubeconfig) }

func restConfig(kubeconfig string) (*rest.Config, error) {
	var cfg *rest.Config
	var err error
	if kubeconfig != "" {
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfig)
		if err != nil {
			return nil, fmt.Errorf("load kubeconfig %q: %w", kubeconfig, err)
		}
	} else {
		cfg, err = rest.InClusterConfig()
		if err != nil {
			return nil, fmt.Errorf("in-cluster config (set --kubeconfig to run outside a cluster): %w", err)
		}
	}
	return cfg, nil
}

// AdminClients builds the clients of the kubepulse CLI from the admin's
// kubeconfig: path (empty = the usual loading rules, $KUBECONFIG or
// ~/.kube/config) and context (empty = the current context). Unlike the
// agent it never falls back to an in-cluster config.
func AdminClients(kubeconfig, kubeContext string) (dynamic.Interface, kubernetes.Interface, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = kubeconfig
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules,
		&clientcmd.ConfigOverrides{CurrentContext: kubeContext}).ClientConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("load kubeconfig: %w", err)
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	return dyn, cs, nil
}
