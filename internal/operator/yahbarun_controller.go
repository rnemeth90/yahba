package operator

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	yahbaapi "github.com/rnemeth90/yahba/api/v1alpha1"
	"github.com/rnemeth90/yahba/internal/api"
	"github.com/rnemeth90/yahba/internal/report"
)

const (
	finalizerName       = "loadtest.yahba.dev/finalizer"
	coordinatorPort     = int32(9090)
	reconcileInterval   = 2 * time.Second
	maxCoordinatorReply = 4 << 20
)

type YahbaRunReconciler struct {
	client.Client
	Scheme     *runtime.Scheme
	HTTPClient *http.Client
	Recorder   record.EventRecorder
}

func (r *YahbaRunReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	run := &yahbaapi.YahbaRun{}
	if err := r.Get(ctx, req.NamespacedName, run); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !run.DeletionTimestamp.IsZero() {
		if controllerutil.ContainsFinalizer(run, finalizerName) {
			if err := r.cleanup(ctx, run); err != nil {
				return ctrl.Result{}, err
			}
			controllerutil.RemoveFinalizer(run, finalizerName)
			return ctrl.Result{}, r.Update(ctx, run)
		}
		return ctrl.Result{}, nil
	}

	if !controllerutil.ContainsFinalizer(run, finalizerName) {
		controllerutil.AddFinalizer(run, finalizerName)
		return ctrl.Result{Requeue: true}, r.Update(ctx, run)
	}

	if isTerminal(run.Status.Phase) {
		return ctrl.Result{}, r.cleanup(ctx, run)
	}

	spec := run.Spec.WithDefaults()
	if err := spec.Validate(); err != nil {
		return r.finish(ctx, run, yahbaapi.YahbaRunFailed, err.Error(), nil)
	}
	if run.Status.StartedAt != nil && time.Since(run.Status.StartedAt.Time) > time.Duration(spec.RunTimeoutSeconds)*time.Second {
		return r.finish(ctx, run, yahbaapi.YahbaRunFailed, "run timed out", nil)
	}

	if run.Status.Phase == "" || run.Status.Phase == yahbaapi.YahbaRunPending {
		if err := r.setProgress(ctx, run, yahbaapi.YahbaRunProvisioning, "Creating coordinator and agents"); err != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.ensureResources(ctx, run, spec); err != nil {
		return ctrl.Result{}, err
	}

	runtimeID, ready, err := r.runtimeFingerprint(ctx, run, spec.AgentCount)
	if err != nil {
		return ctrl.Result{}, err
	}
	if !ready {
		return ctrl.Result{RequeueAfter: reconcileInterval}, nil
	}
	if run.Status.SubmissionAttempted && run.Status.RuntimeFingerprint != runtimeID {
		return r.finish(ctx, run, yahbaapi.YahbaRunFailed, "coordinator or agent pods restarted during the run; refusing to replay traffic", nil)
	}
	if run.Status.TestID == "" {
		testConfig, err := r.buildTestConfig(ctx, run, spec)
		if err != nil {
			if apierrors.IsNotFound(err) {
				if statusErr := r.setProgress(ctx, run, yahbaapi.YahbaRunProvisioning, err.Error()); statusErr != nil {
					return ctrl.Result{}, statusErr
				}
				return ctrl.Result{RequeueAfter: reconcileInterval}, nil
			}
			return r.finish(ctx, run, yahbaapi.YahbaRunFailed, err.Error(), nil)
		}

		agentNames, namesReady, err := r.readyAgentNames(ctx, run, spec.AgentCount)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !namesReady {
			return ctrl.Result{RequeueAfter: reconcileInterval}, nil
		}
		testConfig.AgentNames = agentNames
		if !run.Status.SubmissionAttempted {
			registeredAgents := &[]api.AgentInfo{}
			_, err = r.coordinatorRequest(ctx, run, http.MethodGet, "/api/v1/agents", nil, "", registeredAgents)
			if err != nil {
				if statusErr := r.setProgress(ctx, run, yahbaapi.YahbaRunProvisioning, "Waiting for agents to register"); statusErr != nil {
					return ctrl.Result{}, statusErr
				}
				return ctrl.Result{RequeueAfter: reconcileInterval}, nil
			}
			registered := make(map[string]bool, len(*registeredAgents))
			for _, agent := range *registeredAgents {
				if agent.Status == "idle" {
					registered[agent.Name] = true
				}
			}
			for _, name := range agentNames {
				if !registered[name] {
					if err := r.setProgress(ctx, run, yahbaapi.YahbaRunProvisioning, "Waiting for agents to register"); err != nil {
						return ctrl.Result{}, err
					}
					return ctrl.Result{RequeueAfter: reconcileInterval}, nil
				}
			}
		}
		return r.submitOrWait(ctx, run, spec, testConfig, runtimeID)
	}

	if err := r.pollTest(ctx, run); err != nil {
		var httpErr *coordinatorHTTPError
		if errors.As(err, &httpErr) && httpErr.statusCode == http.StatusNotFound {
			return r.finish(ctx, run, yahbaapi.YahbaRunFailed, "coordinator lost the submitted test state", nil)
		}
		if statusErr := r.setProgress(ctx, run, yahbaapi.YahbaRunRunning, "Waiting for coordinator: "+err.Error()); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{RequeueAfter: reconcileInterval}, nil
	}

	return ctrl.Result{RequeueAfter: reconcileInterval}, nil
}

func (r *YahbaRunReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&yahbaapi.YahbaRun{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Complete(r)
}

func (r *YahbaRunReconciler) submitOrWait(
	ctx context.Context,
	run *yahbaapi.YahbaRun,
	spec yahbaapi.YahbaRunSpec,
	testConfig api.TestConfig,
	runtimeID string,
) (ctrl.Result, error) {
	if !run.Status.SubmissionAttempted {
		if err := r.updateStatus(ctx, run, func(status *yahbaapi.YahbaRunStatus) {
			status.Phase = yahbaapi.YahbaRunProvisioning
			status.Message = "Submitting test to coordinator"
			status.RuntimeFingerprint = runtimeID
			status.SubmissionAttempted = true
			status.AgentCount = spec.AgentCount
			now := metav1.Now()
			status.StartedAt = &now
		}); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	if run.Status.RuntimeFingerprint != runtimeID {
		return r.finish(ctx, run, yahbaapi.YahbaRunFailed, "coordinator or agent pods restarted before test submission; refusing to replay traffic", nil)
	}

	var submitted api.TestSubmissionResponse
	statusCode, err := r.coordinatorRequest(ctx, run, http.MethodPost, "/api/v1/tests", testConfig, run.UID, &submitted)
	if err != nil {
		if statusCode == http.StatusConflict {
			return ctrl.Result{RequeueAfter: reconcileInterval}, nil
		}
		if statusCode >= 400 && statusCode < 500 {
			return r.finish(ctx, run, yahbaapi.YahbaRunFailed, err.Error(), nil)
		}
		return ctrl.Result{}, err
	}
	if submitted.TestID == "" {
		return r.finish(ctx, run, yahbaapi.YahbaRunFailed, "coordinator returned an empty test ID", nil)
	}

	now := metav1.Now()
	if err := r.updateStatus(ctx, run, func(status *yahbaapi.YahbaRunStatus) {
		status.Phase = yahbaapi.YahbaRunRunning
		status.Message = "Test submitted"
		status.TestID = submitted.TestID
		status.AgentCount = spec.AgentCount
		status.StartedAt = &now
	}); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: reconcileInterval}, nil
}

func (r *YahbaRunReconciler) pollTest(ctx context.Context, run *yahbaapi.YahbaRun) error {
	endpoint := "/api/v1/tests/" + run.Status.TestID + "?summary=true"
	var status api.TestStatusResponse
	_, err := r.coordinatorRequest(ctx, run, http.MethodGet, endpoint, nil, "", &status)
	if err != nil {
		return err
	}

	switch status.Status {
	case "complete":
		if status.Report == nil {
			_, err = r.finish(ctx, run, yahbaapi.YahbaRunFailed, "coordinator completed the test without a report", nil)
			return err
		}
		summary := reportSummary(status.Report)
		_, err = r.finish(ctx, run, yahbaapi.YahbaRunSucceeded, "Test completed", &summary)
		return err
	case "error":
		message := status.Error
		if message == "" {
			message = "coordinator reported a test error"
		}
		_, err = r.finish(ctx, run, yahbaapi.YahbaRunFailed, message, nil)
		return err
	default:
		return r.updateStatus(ctx, run, func(current *yahbaapi.YahbaRunStatus) {
			current.Phase = yahbaapi.YahbaRunRunning
			current.AgentCount = int32(status.AgentCount)
			current.ReportsReceived = int32(status.ReportsReceived)
			current.Message = "Test is running"
		})
	}
}

func (r *YahbaRunReconciler) coordinatorRequest(
	ctx context.Context,
	run *yahbaapi.YahbaRun,
	method string,
	path string,
	body any,
	idempotencyKey types.UID,
	result any,
) (int, error) {
	endpoint, err := api.CoordinatorEndpoint(coordinatorAddress(run), path)
	if err != nil {
		return 0, err
	}

	var requestBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		requestBody = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, requestBody)
	if err != nil {
		return 0, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", string(idempotencyKey))
	}

	httpClient := r.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()

	if response.StatusCode >= http.StatusBadRequest {
		var apiError api.ErrorResponse
		_ = json.NewDecoder(io.LimitReader(response.Body, maxCoordinatorReply)).Decode(&apiError)
		if apiError.Error == "" {
			apiError.Error = response.Status
		}
		return response.StatusCode, &coordinatorHTTPError{statusCode: response.StatusCode, message: apiError.Error}
	}
	if result != nil && response.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(io.LimitReader(response.Body, maxCoordinatorReply)).Decode(result); err != nil {
			return response.StatusCode, err
		}
	}
	return response.StatusCode, nil
}

func (r *YahbaRunReconciler) buildTestConfig(ctx context.Context, run *yahbaapi.YahbaRun, spec yahbaapi.YahbaRunSpec) (api.TestConfig, error) {
	headers, err := r.secretValue(ctx, run.Namespace, spec.Test.HeadersSecretKeyRef)
	if err != nil {
		return api.TestConfig{}, fmt.Errorf("reading headers Secret: %w", err)
	}
	body, err := r.secretValue(ctx, run.Namespace, spec.Test.BodySecretKeyRef)
	if err != nil {
		return api.TestConfig{}, fmt.Errorf("reading body Secret: %w", err)
	}
	if (spec.Test.Method == "POST" || spec.Test.Method == "PUT") && len(body) == 0 {
		return api.TestConfig{}, fmt.Errorf("body Secret key must contain a non-empty value for %s requests", spec.Test.Method)
	}

	return api.TestConfig{
		URL:              spec.Test.URL,
		Method:           spec.Test.Method,
		Headers:          string(headers),
		Body:             string(body),
		Requests:         int(spec.Test.Requests),
		RPS:              int(spec.Test.RPS),
		AgentCount:       int(spec.AgentCount),
		Workers:          int(spec.Test.Workers),
		Timeout:          int(spec.Test.RequestTimeoutSeconds),
		Insecure:         spec.Test.Insecure,
		KeepAlive:        spec.Test.KeepAlive,
		HTTP2:            spec.Test.HTTP2,
		Compression:      spec.Test.Compression,
		ReuseConnections: spec.Test.ReuseConnections,
		RandomUserAgent:  spec.Test.RandomUserAgent,
	}, nil
}

func (r *YahbaRunReconciler) secretValue(ctx context.Context, namespace string, selector *corev1.SecretKeySelector) ([]byte, error) {
	if selector == nil {
		return nil, nil
	}
	secret := &corev1.Secret{}
	err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: selector.Name}, secret)
	if apierrors.IsNotFound(err) && selector.Optional != nil && *selector.Optional {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	value, ok := secret.Data[selector.Key]
	if !ok {
		if selector.Optional != nil && *selector.Optional {
			return nil, nil
		}
		return nil, fmt.Errorf("key %q is missing from Secret %q", selector.Key, selector.Name)
	}
	return value, nil
}

func (r *YahbaRunReconciler) ensureResources(ctx context.Context, run *yahbaapi.YahbaRun, spec yahbaapi.YahbaRunSpec) error {
	service := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: resourceName(run.Name, "coordinator"), Namespace: run.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, service, func() error {
		service.Labels = labelsForRun(run, "coordinator")
		service.Spec.Selector = labelsForRun(run, "coordinator")
		service.Spec.Type = corev1.ServiceTypeClusterIP
		service.Spec.Ports = []corev1.ServicePort{{
			Name:       "http",
			Port:       coordinatorPort,
			TargetPort: intstr.FromInt32(coordinatorPort),
			Protocol:   corev1.ProtocolTCP,
		}}
		return controllerutil.SetControllerReference(run, service, r.Scheme)
	})
	if err != nil {
		return fmt.Errorf("ensuring coordinator Service: %w", err)
	}

	for _, role := range []string{"coordinator", "agent"} {
		deployment := deploymentFor(run, spec, role)
		_, err := controllerutil.CreateOrUpdate(ctx, r.Client, deployment, func() error {
			deployment.Spec = *deploymentFor(run, spec, role).Spec.DeepCopy()
			deployment.Labels = labelsForRun(run, role)
			return controllerutil.SetControllerReference(run, deployment, r.Scheme)
		})
		if err != nil {
			return fmt.Errorf("ensuring %s Deployment: %w", role, err)
		}
	}
	return nil
}

func deploymentFor(run *yahbaapi.YahbaRun, spec yahbaapi.YahbaRunSpec, role string) *appsv1.Deployment {
	labelsForComponent := labelsForRun(run, role)
	replicas := int32(1)
	args := []string{"coordinator", "--port=:" + strconv.Itoa(int(coordinatorPort))}
	containerPorts := []corev1.ContainerPort{{Name: "http", ContainerPort: coordinatorPort, Protocol: corev1.ProtocolTCP}}
	var probes *corev1.Probe
	var readinessProbe *corev1.Probe
	if role == "agent" {
		replicas = spec.AgentCount
		address := "http://" + resourceName(run.Name, "coordinator") + "." + run.Namespace + ".svc:" + strconv.Itoa(int(coordinatorPort))
		args = []string{"agent", "--coordinator=" + address}
		containerPorts = nil
	} else {
		probes = &corev1.Probe{
			ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromString("http")}},
			PeriodSeconds:       10,
			TimeoutSeconds:      2,
			FailureThreshold:    3,
			InitialDelaySeconds: 2,
		}
		readinessProbe = &corev1.Probe{
			ProbeHandler:        corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/readyz", Port: intstr.FromString("http")}},
			PeriodSeconds:       5,
			TimeoutSeconds:      2,
			FailureThreshold:    3,
			InitialDelaySeconds: 1,
		}
	}

	securityContext := &corev1.SecurityContext{
		AllowPrivilegeEscalation: boolPointer(false),
		ReadOnlyRootFilesystem:   boolPointer(true),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      resourceName(run.Name, role),
			Namespace: run.Namespace,
			Labels:    labelsForComponent,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labelsForComponent},
			Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labelsForComponent},
				Spec: corev1.PodSpec{
					TerminationGracePeriodSeconds: int64Pointer(10),
					Containers: []corev1.Container{{
						Name:            "yahba",
						Image:           spec.Image,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Args:            args,
						Ports:           containerPorts,
						LivenessProbe:   probes,
						ReadinessProbe:  readinessProbe,
						SecurityContext: securityContext,
					}},
				},
			},
		},
	}
}

func (r *YahbaRunReconciler) runtimeFingerprint(ctx context.Context, run *yahbaapi.YahbaRun, agentCount int32) (string, bool, error) {
	coordinatorPods, err := r.listReadyPods(ctx, run, "coordinator")
	if err != nil {
		return "", false, err
	}
	agentPods, err := r.listReadyPods(ctx, run, "agent")
	if err != nil {
		return "", false, err
	}
	if len(coordinatorPods) != 1 || len(agentPods) != int(agentCount) {
		return "", false, nil
	}

	identities := make([]string, 0, len(coordinatorPods)+len(agentPods))
	for _, pod := range append(coordinatorPods, agentPods...) {
		restarts := int32(0)
		for _, status := range pod.Status.ContainerStatuses {
			restarts += status.RestartCount
		}
		identities = append(identities, string(pod.UID)+"/"+strconv.Itoa(int(restarts)))
	}
	sort.Strings(identities)
	sum := sha256.Sum256([]byte(strings.Join(identities, "\n")))
	return hex.EncodeToString(sum[:]), true, nil
}

func (r *YahbaRunReconciler) readyAgentNames(ctx context.Context, run *yahbaapi.YahbaRun, agentCount int32) ([]string, bool, error) {
	pods, err := r.listReadyPods(ctx, run, "agent")
	if err != nil {
		return nil, false, err
	}
	if len(pods) != int(agentCount) {
		return nil, false, nil
	}
	names := make([]string, 0, len(pods))
	for _, pod := range pods {
		names = append(names, pod.Name)
	}
	sort.Strings(names)
	return names, true, nil
}

func (r *YahbaRunReconciler) listReadyPods(ctx context.Context, run *yahbaapi.YahbaRun, role string) ([]corev1.Pod, error) {
	pods := &corev1.PodList{}
	if err := r.List(ctx, pods,
		client.InNamespace(run.Namespace),
		client.MatchingLabels(labelsForRun(run, role)),
	); err != nil {
		return nil, err
	}
	ready := make([]corev1.Pod, 0, len(pods.Items))
	for _, pod := range pods.Items {
		if pod.DeletionTimestamp == nil && isPodReady(&pod) {
			ready = append(ready, pod)
		}
	}
	return ready, nil
}

func isPodReady(pod *corev1.Pod) bool {
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func (r *YahbaRunReconciler) finish(
	ctx context.Context,
	run *yahbaapi.YahbaRun,
	phase yahbaapi.YahbaRunPhase,
	message string,
	summary *yahbaapi.YahbaRunSummary,
) (ctrl.Result, error) {
	now := metav1.Now()
	if err := r.updateStatus(ctx, run, func(status *yahbaapi.YahbaRunStatus) {
		status.Phase = phase
		status.Message = message
		status.CompletedAt = &now
		status.Summary = summary
	}); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.cleanup(ctx, run); err != nil {
		return ctrl.Result{}, err
	}
	if r.Recorder != nil {
		eventType := corev1.EventTypeNormal
		if phase == yahbaapi.YahbaRunFailed {
			eventType = corev1.EventTypeWarning
		}
		r.Recorder.Event(run, eventType, string(phase), message)
	}
	return ctrl.Result{}, nil
}

func (r *YahbaRunReconciler) cleanup(ctx context.Context, run *yahbaapi.YahbaRun) error {
	resources := []client.Object{
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: resourceName(run.Name, "agent"), Namespace: run.Namespace}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: resourceName(run.Name, "coordinator"), Namespace: run.Namespace}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: resourceName(run.Name, "coordinator"), Namespace: run.Namespace}},
	}
	for _, resource := range resources {
		if err := r.Delete(ctx, resource); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func (r *YahbaRunReconciler) setProgress(ctx context.Context, run *yahbaapi.YahbaRun, phase yahbaapi.YahbaRunPhase, message string) error {
	return r.updateStatus(ctx, run, func(status *yahbaapi.YahbaRunStatus) {
		status.Phase = phase
		status.Message = message
	})
}

func (r *YahbaRunReconciler) updateStatus(ctx context.Context, run *yahbaapi.YahbaRun, mutate func(*yahbaapi.YahbaRunStatus)) error {
	before := run.DeepCopy().Status
	mutate(&run.Status)
	if equalStatus(before, run.Status) {
		return nil
	}
	return r.Status().Update(ctx, run)
}

func equalStatus(a, b yahbaapi.YahbaRunStatus) bool {
	return reflect.DeepEqual(a, b)
}

func reportSummary(rpt *report.Report) yahbaapi.YahbaRunSummary {
	return yahbaapi.YahbaRunSummary{
		TotalRequests:     int32(rpt.TotalRequests),
		Successes:         int32(rpt.Successes),
		Failures:          int32(rpt.Failures),
		RequestsPerSecond: rpt.Throughput.RequestsPerSecond,
		Duration:          rpt.Duration.String(),
		LatencyP50:        rpt.Latency.P50,
		LatencyP95:        rpt.Latency.P95,
		LatencyP99:        rpt.Latency.P99,
	}
}

func coordinatorAddress(run *yahbaapi.YahbaRun) string {
	return "http://" + resourceName(run.Name, "coordinator") + "." + run.Namespace + ".svc:" + strconv.Itoa(int(coordinatorPort))
}

func labelsForRun(run *yahbaapi.YahbaRun, role string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "yahba",
		"app.kubernetes.io/managed-by": "yahba-operator",
		"yahba.dev/run-uid":            string(run.UID),
		"yahba.dev/component":          role,
	}
}

func resourceName(runName, suffix string) string {
	name := runName + "-" + suffix
	if len(name) <= 63 {
		return name
	}
	maxPrefix := 63 - len(suffix) - 1
	return strings.TrimRight(runName[:maxPrefix], "-") + "-" + suffix
}

func isTerminal(phase yahbaapi.YahbaRunPhase) bool {
	return phase == yahbaapi.YahbaRunSucceeded || phase == yahbaapi.YahbaRunFailed
}

func boolPointer(value bool) *bool { return &value }

func int64Pointer(value int64) *int64 { return &value }

type coordinatorHTTPError struct {
	statusCode int
	message    string
}

func (e *coordinatorHTTPError) Error() string {
	return fmt.Sprintf("coordinator returned HTTP %d: %s", e.statusCode, e.message)
}
