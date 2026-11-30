package v1alpha1

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestYahbaRunSpecValidate(t *testing.T) {
	tests := []struct {
		name    string
		spec    YahbaRunSpec
		wantErr bool
	}{
		{
			name: "valid GET run",
			spec: YahbaRunSpec{
				Image:      "yahba:test",
				AgentCount: 2,
				Test: YahbaTestSpec{
					URL:      "https://example.test/health",
					Method:   "GET",
					Requests: 20,
					RPS:      10,
					Workers:  2,
				},
			},
		},
		{
			name: "rate below agent count",
			spec: YahbaRunSpec{
				Image:      "yahba:test",
				AgentCount: 2,
				Test: YahbaTestSpec{
					URL:      "https://example.test",
					Method:   "GET",
					Requests: 10,
					RPS:      1,
					Workers:  1,
				},
			},
			wantErr: true,
		},
		{
			name: "POST requires body secret",
			spec: YahbaRunSpec{
				Image:      "yahba:test",
				AgentCount: 1,
				Test: YahbaTestSpec{
					URL:      "https://example.test",
					Method:   "POST",
					Requests: 10,
					RPS:      1,
					Workers:  1,
				},
			},
			wantErr: true,
		},
		{
			name: "credentials cannot be embedded in URL",
			spec: YahbaRunSpec{
				Image:      "yahba:test",
				AgentCount: 1,
				Test: YahbaTestSpec{
					URL:      "https://user:password@example.test",
					Method:   "GET",
					Requests: 10,
					RPS:      1,
					Workers:  1,
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.spec.WithDefaults().Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestYahbaRunDeepCopy(t *testing.T) {
	run := &YahbaRun{
		ObjectMeta: metav1.ObjectMeta{Name: "sample"},
		Spec: YahbaRunSpec{
			Test: YahbaTestSpec{
				HeadersSecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "headers"},
					Key:                  "data",
				},
			},
		},
		Status: YahbaRunStatus{
			Summary: &YahbaRunSummary{TotalRequests: 5},
		},
	}
	copy := run.DeepCopy()
	copy.Spec.Test.HeadersSecretKeyRef.Name = "changed"
	copy.Status.Summary.TotalRequests = 99
	if run.Spec.Test.HeadersSecretKeyRef.Name != "headers" || run.Status.Summary.TotalRequests != 5 {
		t.Fatal("DeepCopy() did not isolate pointer fields")
	}
}
