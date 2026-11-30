package operator

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	yahbaapi "github.com/rnemeth90/yahba/api/v1alpha1"
	wireapi "github.com/rnemeth90/yahba/internal/api"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestReconcileRunsAndCleansUpDistributedTest(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := yahbaapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	run := &yahbaapi.YahbaRun{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "smoke-test",
			Namespace: "tests",
			UID:       types.UID("run-uid"),
		},
		Spec: yahbaapi.YahbaRunSpec{
			Image:      "yahba:test",
			AgentCount: 1,
			Test: yahbaapi.YahbaTestSpec{
				URL:      "http://target.test/",
				Requests: 10,
				RPS:      5,
			},
		},
	}
	kubeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(run).
		WithStatusSubresource(run).
		Build()

	var submissionCount int
	httpClient := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/agents":
			return jsonResponse(request, http.StatusOK, `[{"id":"agent-id","name":"smoke-test-agent-pod","status":"idle"}]`), nil
		case request.Method == http.MethodPost && request.URL.Path == "/api/v1/tests":
			submissionCount++
			if got := request.Header.Get("Idempotency-Key"); got != "run-uid" {
				t.Errorf("Idempotency-Key = %q, want run-uid", got)
			}
			var config wireapi.TestConfig
			if err := json.NewDecoder(request.Body).Decode(&config); err != nil {
				t.Fatal(err)
			}
			if config.AgentCount != 1 || config.Requests != 10 || config.RPS != 5 || len(config.AgentNames) != 1 || config.AgentNames[0] != "smoke-test-agent-pod" {
				t.Errorf("submitted config = %+v", config)
			}
			return jsonResponse(request, http.StatusOK, `{"test_id":"test-id"}`), nil
		case request.Method == http.MethodGet && request.URL.Path == "/api/v1/tests/test-id":
			if request.URL.Query().Get("summary") != "true" {
				t.Errorf("summary query was not requested")
			}
			return jsonResponse(request, http.StatusOK, `{
				"id":"test-id","status":"complete","agent_count":1,"reports_received":1,
				"report":{"total_requests":10,"success":10,"failures":0,"duration":1000000000,
					"throughput":{"requests_per_second":5},"latency":{"p50":"1ms","p95":"2ms","p99":"3ms"}}
			}`), nil
		default:
			t.Errorf("unexpected coordinator request: %s %s", request.Method, request.URL)
			return jsonResponse(request, http.StatusNotFound, `{}`), nil
		}
	})}

	reconciler := &YahbaRunReconciler{
		Client:     kubeClient,
		Scheme:     scheme,
		HTTPClient: httpClient,
	}
	request := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: run.Namespace, Name: run.Name}}

	if _, err := reconciler.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	if _, err := reconciler.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	if err := addReadyPods(ctx, kubeClient, run); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := reconciler.Reconcile(ctx, request); err != nil {
			t.Fatal(err)
		}
	}

	current := &yahbaapi.YahbaRun{}
	if err := kubeClient.Get(ctx, request.NamespacedName, current); err != nil {
		t.Fatal(err)
	}
	if current.Status.Phase != yahbaapi.YahbaRunSucceeded {
		t.Fatalf("phase = %q, want %q (message: %s)", current.Status.Phase, yahbaapi.YahbaRunSucceeded, current.Status.Message)
	}
	if current.Status.Summary == nil || current.Status.Summary.TotalRequests != 10 || current.Status.Summary.LatencyP99 != "3ms" {
		t.Fatalf("unexpected summary: %+v", current.Status.Summary)
	}
	if submissionCount != 1 {
		t.Fatalf("submission count = %d, want 1", submissionCount)
	}

	for _, resource := range []struct {
		name string
		obj  client.Object
	}{
		{name: resourceName(run.Name, "coordinator"), obj: &corev1.Service{}},
		{name: resourceName(run.Name, "coordinator"), obj: &appsv1.Deployment{}},
		{name: resourceName(run.Name, "agent"), obj: &appsv1.Deployment{}},
	} {
		key := types.NamespacedName{Namespace: run.Namespace, Name: resource.name}
		if err := kubeClient.Get(ctx, key, resource.obj); err == nil {
			t.Errorf("resource %s still exists after completion", key)
		}
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func jsonResponse(request *http.Request, status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}
}

func addReadyPods(ctx context.Context, kubeClient client.Client, run *yahbaapi.YahbaRun) error {
	for _, role := range []string{"coordinator", "agent"} {
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      run.Name + "-" + role + "-pod",
				Namespace: run.Namespace,
				UID:       types.UID(role + "-uid"),
				Labels:    labelsForRun(run, role),
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				Conditions: []corev1.PodCondition{{
					Type: corev1.PodReady, Status: corev1.ConditionTrue,
				}},
				ContainerStatuses: []corev1.ContainerStatus{{Name: "yahba", Ready: true}},
			},
		}
		if err := kubeClient.Create(ctx, pod); err != nil {
			return err
		}
	}
	return nil
}
