package coordinator

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/rnemeth90/yahba/internal/api"
	"github.com/rnemeth90/yahba/internal/logger"
	"github.com/rnemeth90/yahba/internal/report"
)

// agentState tracks a connected agent.
type agentState struct {
	Info         api.AgentRegistration
	Status       string // idle, running
	RegisteredAt time.Time
}

// testState tracks a distributed test.
type testState struct {
	ID               string
	Config           api.TestConfig
	Status           string // pending, running, complete, error
	Agents           []string
	Reports          map[string]*report.Report
	AggregatedReport *report.Report
	CreatedAt        time.Time
	Error            string
}

// Coordinator manages agents and distributed tests.
type Coordinator struct {
	mu            sync.RWMutex
	agents        map[string]*agentState
	tests         map[string]*testState
	work          map[string]*api.WorkAssignment // agentID -> pending assignment
	submissions   map[string]submission
	logger        *logger.Logger
	listenAddress string
}

type submission struct {
	testID      string
	fingerprint [32]byte
}

// New creates a new Coordinator.
func New(listenAddress string, log *logger.Logger) *Coordinator {
	return &Coordinator{
		agents:        make(map[string]*agentState),
		tests:         make(map[string]*testState),
		work:          make(map[string]*api.WorkAssignment),
		submissions:   make(map[string]submission),
		logger:        log,
		listenAddress: listenAddress,
	}
}

// Run starts the coordinator HTTP server.
func (c *Coordinator) Run(ctx context.Context) error {
	server := &http.Server{
		Addr:              c.listenAddress,
		Handler:           c.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveErr := make(chan error, 1)

	go func() {
		err := server.ListenAndServe()
		if err != nil && err != http.ErrServerClosed {
			serveErr <- err
		}
	}()

	c.logger.Info("Coordinator listening on %s", c.listenAddress)
	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdownCtx)
	}
}

// Handler returns the coordinator HTTP API.
func (c *Coordinator) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /api/v1/register", c.handleRegister)
	mux.HandleFunc("GET /api/v1/agents", c.handleListAgents)
	mux.HandleFunc("POST /api/v1/tests", c.handleSubmitTest)
	mux.HandleFunc("GET /api/v1/tests/{id}", c.handleGetTest)
	mux.HandleFunc("GET /api/v1/work/{agentID}", c.handleGetWork)
	mux.HandleFunc("POST /api/v1/results/{agentID}", c.handlePostResults)

	return mux
}

// --- Handlers ---

// handleRegister registers a new agent.
func (c *Coordinator) handleRegister(w http.ResponseWriter, r *http.Request) {
	var reg api.AgentRegistration
	if err := json.NewDecoder(r.Body).Decode(&reg); err != nil {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "invalid request body"})
		return
	}

	reg.ID = generateID()

	c.mu.Lock()
	c.agents[reg.ID] = &agentState{
		Info:         reg,
		Status:       "idle",
		RegisteredAt: time.Now(),
	}
	c.mu.Unlock()

	c.logger.Info("Agent registered: %s (id: %s)", reg.Name, reg.ID)
	writeJSON(w, http.StatusOK, reg)
}

// handleListAgents returns all registered agents.
func (c *Coordinator) handleListAgents(w http.ResponseWriter, r *http.Request) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	agents := make([]api.AgentInfo, 0, len(c.agents))
	for _, a := range c.agents {
		agents = append(agents, api.AgentInfo{
			ID:     a.Info.ID,
			Name:   a.Info.Name,
			Status: a.Status,
		})
	}

	writeJSON(w, http.StatusOK, agents)
}

// handleSubmitTest accepts a new test, splits work across idle agents.
func (c *Coordinator) handleSubmitTest(w http.ResponseWriter, r *http.Request) {
	var tc api.TestConfig
	if err := json.NewDecoder(r.Body).Decode(&tc); err != nil {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "invalid request body"})
		return
	}

	encodedConfig, err := json.Marshal(tc)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "invalid test configuration"})
		return
	}
	fingerprint := sha256.Sum256(encodedConfig)
	idempotencyKey := r.Header.Get("Idempotency-Key")
	if len(idempotencyKey) > 200 {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "Idempotency-Key must be at most 200 characters"})
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if tc.AgentCount < 0 {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "agent count cannot be negative"})
		return
	}

	if idempotencyKey != "" {
		if existing, ok := c.submissions[idempotencyKey]; ok {
			if existing.fingerprint != fingerprint {
				writeJSON(w, http.StatusConflict, api.ErrorResponse{Error: "Idempotency-Key was already used with a different test configuration"})
				return
			}
			writeJSON(w, http.StatusOK, api.TestSubmissionResponse{TestID: existing.testID})
			return
		}
	}

	// Find idle agents.
	var availableAgents []string
	agentsByName := make(map[string]string, len(c.agents))
	for id, a := range c.agents {
		if a.Status == "idle" {
			availableAgents = append(availableAgents, id)
			agentsByName[a.Info.Name] = id
		}
	}
	sort.Strings(availableAgents)

	if len(availableAgents) == 0 {
		writeJSON(w, http.StatusConflict, api.ErrorResponse{Error: "no idle agents available"})
		return
	}
	agentCount := len(availableAgents)
	if tc.AgentCount > 0 {
		if tc.AgentCount > len(availableAgents) {
			writeJSON(w, http.StatusConflict, api.ErrorResponse{Error: "not enough idle agents available"})
			return
		}
		agentCount = tc.AgentCount
	}
	idleAgents := availableAgents[:agentCount]
	if len(tc.AgentNames) > 0 {
		if len(tc.AgentNames) != agentCount {
			writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "agent_names must match the requested agent count"})
			return
		}
		idleAgents = make([]string, 0, agentCount)
		seenNames := make(map[string]bool, agentCount)
		for _, name := range tc.AgentNames {
			if seenNames[name] {
				writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "agent_names must be unique"})
				return
			}
			seenNames[name] = true
			id, ok := agentsByName[name]
			if !ok {
				writeJSON(w, http.StatusConflict, api.ErrorResponse{Error: "requested agent is not idle"})
				return
			}
			idleAgents = append(idleAgents, id)
		}
	}
	if tc.Requests < agentCount || tc.RPS < agentCount {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "requests and RPS must be at least the number of agents"})
		return
	}

	testID := generateID()
	requestsPerAgent := tc.Requests / agentCount
	rpsPerAgent := tc.RPS / agentCount
	requestRemainder := tc.Requests % agentCount
	rpsRemainder := tc.RPS % agentCount

	c.logger.Info("Test %s: distributing %d requests at %d RPS across %d agents",
		testID, tc.Requests, tc.RPS, agentCount)

	ts := &testState{
		ID:        testID,
		Config:    tc,
		Status:    "running",
		Agents:    idleAgents,
		Reports:   make(map[string]*report.Report),
		CreatedAt: time.Now(),
	}
	c.tests[testID] = ts
	if idempotencyKey != "" {
		c.submissions[idempotencyKey] = submission{testID: testID, fingerprint: fingerprint}
	}

	// Create work assignments for each agent
	for i, agentID := range idleAgents {
		agentConfig := tc
		agentConfig.Requests = requestsPerAgent
		agentConfig.RPS = rpsPerAgent

		if i < requestRemainder {
			agentConfig.Requests++
		}
		if i < rpsRemainder {
			agentConfig.RPS++
		}

		c.work[agentID] = &api.WorkAssignment{
			TestID: testID,
			Config: agentConfig,
		}
		c.agents[agentID].Status = "running"
	}

	writeJSON(w, http.StatusOK, api.TestSubmissionResponse{TestID: testID})
}

// handleGetTest returns the status of a test, including the aggregated report if complete.
func (c *Coordinator) handleGetTest(w http.ResponseWriter, r *http.Request) {
	testID := r.PathValue("id")

	c.mu.RLock()
	defer c.mu.RUnlock()

	ts, ok := c.tests[testID]
	if !ok {
		writeJSON(w, http.StatusNotFound, api.ErrorResponse{Error: "test not found"})
		return
	}

	resp := api.TestStatusResponse{
		ID:              ts.ID,
		Status:          ts.Status,
		AgentCount:      len(ts.Agents),
		ReportsReceived: len(ts.Reports),
		Report:          ts.AggregatedReport,
		Error:           ts.Error,
	}
	if r.URL.Query().Get("summary") == "true" && resp.Report != nil {
		summary := *resp.Report
		summary.Results = nil
		resp.Report = &summary
	}

	writeJSON(w, http.StatusOK, resp)
}

// handleGetWork returns a pending work assignment for the agent, or 204 if none.
func (c *Coordinator) handleGetWork(w http.ResponseWriter, r *http.Request) {
	agentID := r.PathValue("agentID")

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.agents[agentID]; !ok {
		writeJSON(w, http.StatusNotFound, api.ErrorResponse{Error: "agent not found"})
		return
	}

	assignment, ok := c.work[agentID]
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	delete(c.work, agentID)
	writeJSON(w, http.StatusOK, assignment)
}

// handlePostResults receives an agent's report after it finishes its work.
func (c *Coordinator) handlePostResults(w http.ResponseWriter, r *http.Request) {
	agentID := r.PathValue("agentID")
	testID := r.URL.Query().Get("test_id")

	if testID == "" {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: "missing test_id query parameter"})
		return
	}

	var rpt report.Report
	if err := json.NewDecoder(r.Body).Decode(&rpt); err != nil {
		writeJSON(w, http.StatusBadRequest, api.ErrorResponse{Error: fmt.Sprintf("invalid report: %v", err)})
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	agent, ok := c.agents[agentID]
	if !ok {
		writeJSON(w, http.StatusNotFound, api.ErrorResponse{Error: "agent not found"})
		return
	}
	agent.Status = "idle"

	ts, ok := c.tests[testID]
	if !ok {
		writeJSON(w, http.StatusNotFound, api.ErrorResponse{Error: "test not found"})
		return
	}

	ts.Reports[agentID] = &rpt
	c.logger.Info("Test %s: received report from agent %s (%d/%d)",
		testID, agentID, len(ts.Reports), len(ts.Agents))

	// If all agents have reported, aggregate
	if len(ts.Reports) == len(ts.Agents) {
		merged := mergeReports(ts.Reports, ts.Config)
		ts.AggregatedReport = &merged
		ts.Status = "complete"
		c.logger.Info("Test %s: all agents reported, test complete", testID)
	}

	w.WriteHeader(http.StatusOK)
}

// mergeReports combines reports from multiple agents into a single aggregated report.
func mergeReports(reports map[string]*report.Report, cfg api.TestConfig) report.Report {
	merged := report.Report{
		Host:        cfg.URL,
		Method:      cfg.Method,
		StatusCodes: make(map[int]int),
	}

	var earliest, latest time.Time

	for _, r := range reports {
		merged.TotalRequests += r.TotalRequests
		merged.Successes += r.Successes
		merged.Failures += r.Failures
		merged.ErrorBreakdown.ServerErrors += r.ErrorBreakdown.ServerErrors
		merged.ErrorBreakdown.ClientErrors += r.ErrorBreakdown.ClientErrors
		merged.Throughput.TotalBytesSent += r.Throughput.TotalBytesSent
		merged.Throughput.TotalBytesReceived += r.Throughput.TotalBytesReceived
		merged.Results = append(merged.Results, r.Results...)

		for code, count := range r.StatusCodes {
			merged.StatusCodes[code] += count
		}

		if start, err := time.Parse(time.RFC3339, r.StartTime); err == nil {
			if earliest.IsZero() || start.Before(earliest) {
				earliest = start
			}
		}
		if end, err := time.Parse(time.RFC3339, r.EndTime); err == nil {
			if latest.IsZero() || end.After(latest) {
				latest = end
			}
		}
	}

	if !earliest.IsZero() && !latest.IsZero() {
		merged.StartTime = earliest.Format(time.RFC3339)
		merged.EndTime = latest.Format(time.RFC3339)
		merged.Duration = latest.Sub(earliest)
	}

	if merged.Duration > 0 {
		seconds := merged.Duration.Seconds()
		merged.Throughput.BytesSentPerSecond = float64(merged.Throughput.TotalBytesSent) / seconds
		merged.Throughput.BytesReceivedPerSecond = float64(merged.Throughput.TotalBytesReceived) / seconds
		merged.Throughput.RequestsPerSecond = float64(merged.TotalRequests) / seconds
	}

	merged.CalculateLatencyMetrics()

	return merged
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func generateID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
