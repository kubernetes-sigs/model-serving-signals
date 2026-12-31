/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/remotecommand"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

const (
	// exporterMetricsPath is where the exporter serves the contract metrics.
	exporterMetricsPath = "/metrics"

	// Covers pulling the images and loading the model.
	servableTimeout = 15 * time.Minute
	requestTimeout  = 2 * time.Minute
	deleteTimeout   = 2 * time.Minute
	pollInterval    = 2 * time.Second
)

// clientPodName is the pod and container name in test/testdata/client.yaml;
// the test runs curl in it to reach the Services under test.
const clientPodName = "curl"

// publishedExporterImage matches the exporter image the manifests reference,
// in any registry and at any tag; the test deploys E2E_METRICS_EXPORTER_IMAGE
// in its place.
var publishedExporterImage = regexp.MustCompile(`\S+/model-serving-signals/metrics-exporter:\S+`)

// loadManifestsFromDir reads every YAML file in the directory, which may hold several
// documents, into unstructured objects, so any kind can be applied. Any
// reference to the published exporter image is replaced with the image under
// test.
func loadManifestsFromDir(t *testing.T, dir string) []*unstructured.Unstructured {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		t.Fatalf("list manifests in '%s': %v", dir, err)
	}
	if len(files) == 0 {
		t.Fatalf("no YAML manifests in '%s'", dir)
	}
	exporterImage := os.Getenv("E2E_METRICS_EXPORTER_IMAGE")
	if exporterImage == "" {
		t.Fatal("E2E_METRICS_EXPORTER_IMAGE is unset; must pass the exporter image under test")
	}
	objects := make([]*unstructured.Unstructured, 0, len(files))
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read manifest: %v", err)
		}
		manifest := publishedExporterImage.ReplaceAllLiteralString(string(data), exporterImage)
		for doc := range strings.SplitSeq(manifest, "\n---") {
			obj := &unstructured.Unstructured{}
			if err := yaml.Unmarshal([]byte(doc), &obj.Object); err != nil {
				t.Fatalf("decode manifest '%s': %v", file, err)
			}
			if len(obj.Object) == 0 {
				continue
			}
			objects = append(objects, obj)
		}
	}
	return objects
}

// requireEnv returns the value of an environment variable the test cannot run without.
func requireEnv(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Fatalf("%s is unset; run `make test-e2e`", name)
	}
	return value
}

// cluster wraps the clients for the cluster hack/test-e2e.sh runs the test in.
type cluster struct {
	config    *rest.Config
	client    kubernetes.Interface
	k8sClient client.Client // applies the manifests, whatever their kind
	namespace string
}

// newCluster connects to the context in E2E_KUBE_CONTEXT, and skips the test
// when it is unset so a plain `go test ./...` never touches a real cluster.
func newCluster(t *testing.T) *cluster {
	t.Helper()
	kubeContext := os.Getenv("E2E_KUBE_CONTEXT")
	if kubeContext == "" {
		t.Skip("E2E_KUBE_CONTEXT is unset; run `make test-e2e`")
	}
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{CurrentContext: kubeContext},
	).ClientConfig()
	if err != nil {
		t.Fatalf("load kubeconfig context %q: %v", kubeContext, err)
	}
	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		t.Fatalf("create Kubernetes client: %v", err)
	}
	k8sClient, err := client.New(config, client.Options{})
	if err != nil {
		t.Fatalf("create controller-runtime client: %v", err)
	}
	return &cluster{
		config:    config,
		client:    clientset,
		k8sClient: k8sClient,
		namespace: requireEnv(t, "E2E_NAMESPACE"),
	}
}

// deploy creates every object in the given manifests.
func (c *cluster) deploy(t *testing.T, manifests []*unstructured.Unstructured) {
	t.Helper()
	for _, obj := range manifests {
		obj.SetNamespace(c.namespace)
		if err := c.k8sClient.Create(t.Context(), obj); err != nil {
			t.Fatalf("create %s %s: %v", obj.GetKind(), obj.GetName(), err)
		}
	}
}

// cleanup deletes the given objects and waits until all of them are gone.
// Deletion is foreground, so an object is gone only after its dependents, such
// as the pods of a Deployment, are gone too.
func (c *cluster) cleanup(t *testing.T, objects []*unstructured.Unstructured) {
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	for _, obj := range objects {
		err := c.k8sClient.Delete(ctx, obj, client.PropagationPolicy(metav1.DeletePropagationForeground))
		if client.IgnoreNotFound(err) != nil {
			t.Errorf("delete %s %s: %v", obj.GetKind(), obj.GetName(), err)
		}
	}
	err := wait.PollUntilContextCancel(ctx, pollInterval, true, func(ctx context.Context) (bool, error) {
		for _, obj := range objects {
			if err := c.k8sClient.Get(ctx, client.ObjectKeyFromObject(obj), obj); !apierrors.IsNotFound(err) {
				return false, nil
			}
		}
		return true, nil
	})
	if err != nil {
		t.Errorf("wait for the deployed objects to be deleted: %v", err)
	}
}

// endpointPorts groups the three Service ports the e2e test reaches.
type endpointPorts struct {
	inference       int
	engineMetrics   int
	exporterMetrics int
}

// endpoints addresses the ports of one engine's Service, reached with curl
// from the client pod.
type endpoints struct {
	cluster           *cluster
	host              string // the Service's DNS name
	ports             endpointPorts
	engineMetricsPath string // where the engine serves its native metrics
	outputModality    string // what the model generates: textModality or imageModality
}

// Values of E2E_OUTPUT_MODALITY.
const (
	textModality  = "text"
	imageModality = "image"
)

// Names of the Service ports the test reaches. An engine that serves its
// native metrics on the inference port has no engine-metrics port.
const (
	inferencePortName     = "inference"
	engineMetricsPortName = "engine-metrics"
	contractPortName      = "contract"
)

// serviceEndpoints returns the HTTP endpoints of the Service in the given
// manifests, reached with curl from the client pod.
func (c *cluster) serviceEndpoints(t *testing.T, manifests []*unstructured.Unstructured) endpoints {
	t.Helper()
	outputModality := requireEnv(t, "E2E_OUTPUT_MODALITY")
	if outputModality != textModality && outputModality != imageModality {
		t.Fatalf("E2E_OUTPUT_MODALITY is '%s', must be '%s' or '%s'", outputModality, textModality, imageModality)
	}
	for _, obj := range manifests {
		if obj.GetKind() != "Service" {
			continue
		}
		ports := servicePorts(obj)
		inference, ok := ports[inferencePortName]
		if !ok {
			t.Fatalf("service '%s' has no '%s' port", obj.GetName(), inferencePortName)
		}
		engineMetrics, ok := ports[engineMetricsPortName]
		if !ok {
			engineMetrics = inference
		}
		exporterMetrics, ok := ports[contractPortName]
		if !ok {
			t.Fatalf("service '%s' has no '%s' port", obj.GetName(), contractPortName)
		}

		return endpoints{
			cluster:           c,
			host:              fmt.Sprintf("%s.%s.svc", obj.GetName(), c.namespace),
			ports:             endpointPorts{inference: inference, engineMetrics: engineMetrics, exporterMetrics: exporterMetrics},
			engineMetricsPath: requireEnv(t, "E2E_ENGINE_METRICS_PATH"),
			outputModality:    outputModality,
		}
	}
	t.Fatal("the manifests hold no Service to reach the engine through")
	return endpoints{}
}

// servicePorts returns the ports of a Service by name.
func servicePorts(service *unstructured.Unstructured) map[string]int {
	ports := map[string]int{}
	specPorts, _, _ := unstructured.NestedSlice(service.Object, "spec", "ports")
	for _, p := range specPorts {
		port, ok := p.(map[string]any)
		if !ok {
			continue
		}
		name, _ := port["name"].(string)
		// YAML decodes numbers as float64, the API server's response as int64.
		switch number := port["port"].(type) {
		case int64:
			ports[name] = int(number)
		case float64:
			ports[name] = int(number)
		}
	}
	return ports
}

// curl runs curl in the client pod against the URL and returns the response
// body. A non-nil body is sent as a JSON POST. An HTTP error status is an error.
func (c *cluster) curl(ctx context.Context, url string, jsonBody []byte) (string, error) {
	cmd := []string{
		"curl", "--silent", "--show-error", "--fail",
		"--max-time", strconv.Itoa(int(requestTimeout.Seconds())),
	}
	if jsonBody != nil {
		cmd = append(cmd, "--header", "Content-Type: application/json", "--data", string(jsonBody))
	}
	return c.exec(ctx, append(cmd, url))
}

// exec runs a command in the client pod and returns its stdout.
func (c *cluster) exec(ctx context.Context, cmd []string) (string, error) {
	req := c.client.CoreV1().RESTClient().Post().
		Resource("pods").Namespace(c.namespace).Name(clientPodName).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: clientPodName,
			Command:   cmd,
			Stdout:    true,
			Stderr:    true,
		}, scheme.ParameterCodec)
	executor, err := remotecommand.NewSPDYExecutor(c.config, http.MethodPost, req.URL())
	if err != nil {
		return "", fmt.Errorf("create executor: %w", err)
	}
	var stdout, stderr bytes.Buffer
	if err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &stdout, Stderr: &stderr}); err != nil {
		return "", fmt.Errorf("exec in pod %s: %w: %s", clientPodName, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func (e endpoints) url(port int, path string) string {
	return fmt.Sprintf("http://%s:%d%s", e.host, port, path)
}

func (e endpoints) inferenceURL(path string) string { return e.url(e.ports.inference, path) }

// engineMetricsURL is where the engine serves its native metrics. The path is
// E2E_ENGINE_METRICS_PATH, for an engine that does not serve them on /metrics.
func (e endpoints) engineMetricsURL() string {
	return e.url(e.ports.engineMetrics, e.engineMetricsPath)
}

func (e endpoints) exporterMetricsURL() string {
	return e.url(e.ports.exporterMetrics, exporterMetricsPath)
}

// get returns the body of a GET request to the URL.
func (e endpoints) get(ctx context.Context, url string) (string, error) {
	return e.cluster.curl(ctx, url, nil)
}

// scrape fetches a Prometheus text exposition and returns its metric families
// by name. UTF-8 validation accepts engine metric names that contain colons.
func (e endpoints) scrape(ctx context.Context, url string) (map[string]*dto.MetricFamily, error) {
	text, err := e.get(ctx, url)
	if err != nil {
		return nil, err
	}
	textParser := expfmt.NewTextParser(model.UTF8Validation)
	return textParser.TextToMetricFamilies(strings.NewReader(text))
}

// waitForModel polls the frontend until it lists a model and returns its id,
// so the model name comes from the deployed manifest, not from the test.
func waitForModel(t *testing.T, ep endpoints) string {
	t.Helper()
	var id string
	var lastErr error
	err := wait.PollUntilContextTimeout(t.Context(), time.Second, servableTimeout, true, func(ctx context.Context) (bool, error) {
		body, err := ep.get(ctx, ep.inferenceURL("/v1/models"))
		if err != nil {
			lastErr = err
			return false, nil
		}
		var models struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &models); err != nil {
			lastErr = fmt.Errorf("decode /v1/models response: %w", err)
			return false, nil
		}
		if len(models.Data) == 0 {
			lastErr = errors.New("/v1/models listed no models")
			return false, nil
		}
		id = models.Data[0].ID
		return true, nil
	})
	if err != nil {
		t.Fatalf("frontend never listed a model within '%s'; last attempt error: %v", servableTimeout, lastErr)
	}
	return id
}
