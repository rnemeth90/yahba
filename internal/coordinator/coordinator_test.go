package coordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/rnemeth90/yahba/internal/api"
	"github.com/rnemeth90/yahba/internal/logger"
	"github.com/rnemeth90/yahba/internal/report"
)

func TestHealthEndpoints(t *testing.T) {
	coordinator := newTestCoordinator()
	for _, endpoint := range []string{"/healthz", "/readyz"} {
		t.Run(endpoint, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			coordinator.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, endpoint, nil))
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
			}
		})
	}
}

func TestSubmitTestIsIdempotent(t *testing.T) {
	coordinator := newTestCoordinator()
	agentID := registerTestAgent(t, coordinator)
	config := api.TestConfig{
		URL:      "http://example.test",
		Method:   "GET",
		Requests: 4,
		RPS:      2,
		Workers:  1,
	}

	first := submitTest(t, coordinator, "run-uid", config)
	second := submitTest(t, coordinator, "run-uid", config)
	if first.TestID != second.TestID {
		t.Fatalf("test IDs differ: %q != %q", first.TestID, second.TestID)
	}

	recorder := httptest.NewRecorder()
	coordinator.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/work/"+agentID, nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("first work poll status = %d, want %d", recorder.Code, http.StatusOK)
	}
	recorder = httptest.NewRecorder()
	coordinator.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/work/"+agentID, nil))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("second work poll status = %d, want %d", recorder.Code, http.StatusNoContent)
	}

	config.RPS++
	recorder = postTestConfig(t, coordinator, "run-uid", config)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("conflicting submission status = %d, want %d", recorder.Code, http.StatusConflict)
	}
}

func TestSubmitTestUsesRequestedAgentCountAndSplitsRate(t *testing.T) {
	coordinator := newTestCoordinator()
	agentIDs := []string{
		registerTestAgent(t, coordinator),
		registerTestAgent(t, coordinator),
		registerTestAgent(t, coordinator),
	}
	config := api.TestConfig{
		URL:        "http://example.test",
		Method:     "GET",
		Requests:   5,
		RPS:        5,
		AgentCount: 2,
		Workers:    1,
	}
	submitTest(t, coordinator, "run-uid", config)

	var assignedRequests, assignedRPS int
	for _, agentID := range agentIDs {
		recorder := httptest.NewRecorder()
		coordinator.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/work/"+agentID, nil))
		if recorder.Code == http.StatusNoContent {
			continue
		}
		if recorder.Code != http.StatusOK {
			t.Fatalf("work poll status = %d, want %d", recorder.Code, http.StatusOK)
		}
		var assignment api.WorkAssignment
		if err := json.Unmarshal(recorder.Body.Bytes(), &assignment); err != nil {
			t.Fatal(err)
		}
		assignedRequests += assignment.Config.Requests
		assignedRPS += assignment.Config.RPS
	}
	if assignedRequests != config.Requests || assignedRPS != config.RPS {
		t.Fatalf("assigned requests/RPS = %d/%d, want %d/%d", assignedRequests, assignedRPS, config.Requests, config.RPS)
	}
}

func TestSubmitTestTargetsNamedAgents(t *testing.T) {
	coordinator := newTestCoordinator()
	firstAgent := registerTestAgentNamed(t, coordinator, "agent-1")
	secondAgent := registerTestAgentNamed(t, coordinator, "agent-2")
	config := api.TestConfig{
		URL:        "http://example.test",
		Method:     "GET",
		Requests:   4,
		RPS:        2,
		AgentCount: 1,
		AgentNames: []string{"agent-2"},
		Workers:    1,
	}
	submitTest(t, coordinator, "run-uid", config)

	for _, agentID := range []string{firstAgent, secondAgent} {
		recorder := httptest.NewRecorder()
		coordinator.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/work/"+agentID, nil))
		if agentID == firstAgent && recorder.Code != http.StatusNoContent {
			t.Fatalf("untargeted agent received work: status %d", recorder.Code)
		}
		if agentID == secondAgent && recorder.Code != http.StatusOK {
			t.Fatalf("targeted agent poll status = %d, want %d", recorder.Code, http.StatusOK)
		}
	}
}

func TestGetTestSummaryOmitsPerRequestResults(t *testing.T) {
	coordinator := newTestCoordinator()
	coordinator.tests["test-id"] = &testState{
		ID:     "test-id",
		Status: "complete",
		Reports: map[string]*report.Report{
			"agent": {
				TotalRequests: 1,
				Results:       []report.Result{{ResultCode: 200}},
			},
		},
		AggregatedReport: &report.Report{
			TotalRequests: 1,
			Results:       []report.Result{{ResultCode: 200}},
		},
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/tests/test-id?summary=true", nil)
	coordinator.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	var status api.TestStatusResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Report == nil || len(status.Report.Results) != 0 {
		t.Fatalf("summary report results = %#v, want none", status.Report)
	}
}

func TestRunListensOnPodAddressAndShutsDown(t *testing.T) {
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := reserved.Addr().(*net.TCPAddr).Port
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() {
		runErr <- New(":"+strconv.Itoa(port), testLogger()).Run(ctx)
	}()

	endpoint := "http://127.0.0.1:" + strconv.Itoa(port) + "/readyz"
	deadline := time.Now().Add(3 * time.Second)
	for {
		response, err := http.Get(endpoint)
		if err == nil {
			response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("readiness status = %d, want %d", response.StatusCode, http.StatusOK)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("coordinator did not become ready: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run() after cancellation: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run() did not stop after cancellation")
	}
}

func newTestCoordinator() *Coordinator {
	return New(":0", testLogger())
}

func testLogger() *logger.Logger {
	return logger.New("error", "stderr", true)
}

func registerTestAgent(t *testing.T, coordinator *Coordinator) string {
	return registerTestAgentNamed(t, coordinator, "agent-1")
}

func registerTestAgentNamed(t *testing.T, coordinator *Coordinator, name string) string {
	t.Helper()
	encoded, err := json.Marshal(api.AgentRegistration{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	body := bytes.NewReader(encoded)
	recorder := httptest.NewRecorder()
	coordinator.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/register", body))
	if recorder.Code != http.StatusOK {
		t.Fatalf("registration status = %d, want %d: %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	var agent api.AgentRegistration
	if err := json.Unmarshal(recorder.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	return agent.ID
}

func submitTest(t *testing.T, coordinator *Coordinator, key string, config api.TestConfig) api.TestSubmissionResponse {
	t.Helper()
	recorder := postTestConfig(t, coordinator, key, config)
	if recorder.Code != http.StatusOK {
		t.Fatalf("submission status = %d, want %d: %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	var result api.TestSubmissionResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func postTestConfig(t *testing.T, coordinator *Coordinator, key string, config api.TestConfig) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/tests", bytes.NewReader(body))
	request.Header.Set("Idempotency-Key", key)
	recorder := httptest.NewRecorder()
	coordinator.Handler().ServeHTTP(recorder, request)
	return recorder
}
