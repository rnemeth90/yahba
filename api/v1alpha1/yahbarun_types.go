package v1alpha1

import (
	"fmt"
	"net/url"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=ybr
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Agents",type=integer,JSONPath=".status.agentCount"
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=".metadata.creationTimestamp"
type YahbaRun struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   YahbaRunSpec   `json:"spec"`
	Status YahbaRunStatus `json:"status,omitempty"`
}

type YahbaRunSpec struct {
	// Image is the YAHBA container image used for coordinator and agent pods.
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`

	// AgentCount is the number of distributed load-generating agents.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=32
	AgentCount int32 `json:"agentCount"`

	// RunTimeoutSeconds bounds the time allowed for the distributed run.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=3600
	RunTimeoutSeconds int32 `json:"runTimeoutSeconds,omitempty"`

	Test YahbaTestSpec `json:"test"`
}

type YahbaTestSpec struct {
	// URL is the HTTP(S) endpoint to test.
	// +kubebuilder:validation:MinLength=1
	URL string `json:"url"`

	// Method is the HTTP method used for each request.
	// +kubebuilder:validation:Enum=GET;HEAD;POST;PUT;DELETE
	// +kubebuilder:default=GET
	Method string `json:"method,omitempty"`

	// Requests is the total request count across all agents.
	// +kubebuilder:validation:Minimum=1
	Requests int32 `json:"requests"`

	// RPS is the target request rate across all agents.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	RPS int32 `json:"rps"`

	// Workers is the per-agent worker count.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	// +kubebuilder:default=10
	Workers int32 `json:"workers,omitempty"`

	// RequestTimeoutSeconds bounds each request.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:default=10
	RequestTimeoutSeconds int32 `json:"requestTimeoutSeconds,omitempty"`

	// HeadersSecretKeyRef names a key containing comma-separated request headers.
	HeadersSecretKeyRef *corev1.SecretKeySelector `json:"headersSecretKeyRef,omitempty"`

	// BodySecretKeyRef names a key containing the request body.
	BodySecretKeyRef *corev1.SecretKeySelector `json:"bodySecretKeyRef,omitempty"`

	Insecure         bool `json:"insecure,omitempty"`
	KeepAlive        bool `json:"keepAlive,omitempty"`
	HTTP2            bool `json:"http2,omitempty"`
	Compression      bool `json:"compression,omitempty"`
	ReuseConnections bool `json:"reuseConnections,omitempty"`
	RandomUserAgent  bool `json:"randomUserAgent,omitempty"`
}

type YahbaRunPhase string

const (
	YahbaRunPending      YahbaRunPhase = "Pending"
	YahbaRunProvisioning YahbaRunPhase = "Provisioning"
	YahbaRunRunning      YahbaRunPhase = "Running"
	YahbaRunSucceeded    YahbaRunPhase = "Succeeded"
	YahbaRunFailed       YahbaRunPhase = "Failed"
)

type YahbaRunStatus struct {
	Phase               YahbaRunPhase    `json:"phase,omitempty"`
	TestID              string           `json:"testID,omitempty"`
	AgentCount          int32            `json:"agentCount,omitempty"`
	ReportsReceived     int32            `json:"reportsReceived,omitempty"`
	SubmissionAttempted bool             `json:"submissionAttempted,omitempty"`
	RuntimeFingerprint  string           `json:"runtimeFingerprint,omitempty"`
	StartedAt           *metav1.Time     `json:"startedAt,omitempty"`
	CompletedAt         *metav1.Time     `json:"completedAt,omitempty"`
	Message             string           `json:"message,omitempty"`
	Summary             *YahbaRunSummary `json:"summary,omitempty"`
}

type YahbaRunSummary struct {
	TotalRequests     int32   `json:"totalRequests"`
	Successes         int32   `json:"successes"`
	Failures          int32   `json:"failures"`
	RequestsPerSecond float64 `json:"requestsPerSecond"`
	Duration          string  `json:"duration"`
	LatencyP50        string  `json:"latencyP50,omitempty"`
	LatencyP95        string  `json:"latencyP95,omitempty"`
	LatencyP99        string  `json:"latencyP99,omitempty"`
}

// +kubebuilder:object:root=true
type YahbaRunList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []YahbaRun `json:"items"`
}

func (spec YahbaRunSpec) WithDefaults() YahbaRunSpec {
	if spec.AgentCount == 0 {
		spec.AgentCount = 1
	}
	if spec.RunTimeoutSeconds == 0 {
		spec.RunTimeoutSeconds = 3600
	}
	if spec.Test.Method == "" {
		spec.Test.Method = "GET"
	}
	if spec.Test.RPS == 0 {
		spec.Test.RPS = 1
	}
	if spec.Test.Workers == 0 {
		spec.Test.Workers = 10
	}
	if spec.Test.RequestTimeoutSeconds == 0 {
		spec.Test.RequestTimeoutSeconds = 10
	}
	return spec
}

func (spec YahbaRunSpec) Validate() error {
	if spec.Image == "" {
		return fmt.Errorf("spec.image is required")
	}
	if spec.AgentCount < 1 || spec.AgentCount > 32 {
		return fmt.Errorf("spec.agentCount must be between 1 and 32")
	}
	if spec.RunTimeoutSeconds < 1 || spec.RunTimeoutSeconds > 86400 {
		return fmt.Errorf("spec.runTimeoutSeconds must be between 1 and 86400")
	}

	parsedURL, err := url.ParseRequestURI(spec.Test.URL)
	if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" || parsedURL.User != nil {
		return fmt.Errorf("spec.test.url must be an HTTP(S) URL with a host and no embedded credentials")
	}
	switch spec.Test.Method {
	case "GET", "HEAD", "POST", "PUT", "DELETE":
	default:
		return fmt.Errorf("spec.test.method must be GET, HEAD, POST, PUT, or DELETE")
	}
	if spec.Test.Requests < spec.AgentCount || spec.Test.Requests > 1000000 {
		return fmt.Errorf("spec.test.requests must be between agentCount and 1000000")
	}
	if spec.Test.RPS < spec.AgentCount || spec.Test.RPS > 1000 {
		return fmt.Errorf("spec.test.rps must be between agentCount and 1000")
	}
	if spec.Test.Workers < 1 || spec.Test.Workers > 1000 {
		return fmt.Errorf("spec.test.workers must be between 1 and 1000")
	}
	if spec.Test.RequestTimeoutSeconds < 1 || spec.Test.RequestTimeoutSeconds > 3600 {
		return fmt.Errorf("spec.test.requestTimeoutSeconds must be between 1 and 3600")
	}
	if (spec.Test.Method == "POST" || spec.Test.Method == "PUT") && spec.Test.BodySecretKeyRef == nil {
		return fmt.Errorf("spec.test.bodySecretKeyRef is required for %s requests", spec.Test.Method)
	}
	for name, selector := range map[string]*corev1.SecretKeySelector{
		"headersSecretKeyRef": spec.Test.HeadersSecretKeyRef,
		"bodySecretKeyRef":    spec.Test.BodySecretKeyRef,
	} {
		if selector != nil && (selector.Name == "" || selector.Key == "") {
			return fmt.Errorf("spec.test.%s must include name and key", name)
		}
	}
	return nil
}
