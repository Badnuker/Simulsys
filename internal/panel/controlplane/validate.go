package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/shared/semver"
	"simulsys/internal/shared/uuidv7"
)

const (
	DefaultValidateDeadline = 10 * time.Second
	MaxValidateDeadline     = 60 * time.Second
)

var (
	ErrNoEligibleValidationNode = errors.New("no eligible online judge node with lightweight credit available for ValidateProblem")
	ErrValidationTimeout        = errors.New("ValidateProblem exceeded deadline_ms")
	ErrValidationNodeOffline    = errors.New("judge node disconnected during ValidateProblem")
)

// ValidateProblemInput specifies an independent ValidateProblem dispatch over NodeControlService.
type ValidateProblemInput struct {
	PluginID             string
	PluginVersion        string
	RequiredCapabilities []string
	ProblemConfigJSON    []byte
	DatasetDigest        string
	Deadline             time.Duration
}

// ValidateProblemResult carries the raw ValidateProblemResponse and the target Judge Node ID.
type ValidateProblemResult struct {
	ValidationRequestID string
	NodeID              uuid.UUID
	Response            *simulsysv1.ValidateProblemResponse
}

type pendingValidation struct {
	session  *nodeSession
	deadline time.Time
	ch       chan pendingValidationOutcome
}

type pendingValidationOutcome struct {
	resp *simulsysv1.ValidateProblemResponse
	err  error
}

// DatasetTokenIssuer mints scoped tokens bound to a specific validation request, node and dataset.
type DatasetTokenIssuer func(nodeID, validationRequestID, datasetDigest string, ttl time.Duration) (string, error)

// SetDataAccessConfig configures scoped sim_data_* token minting and base URL for ValidateProblem & WorkUnit dispatches.
func (s *Service) SetDataAccessConfig(issuer DatasetTokenIssuer, dataBaseURLFn func() string) {
	s.hub.mu.Lock()
	s.hub.dataTokenIssuer = issuer
	s.hub.dataBaseURLFn = dataBaseURLFn
	s.hub.mu.Unlock()
}

// ValidateProblem executes an independent ValidateProblem request over the real NodeControlService
// bidirectional gRPC stream using a matching node's lightweight Credit:
// - NEVER writes to evaluations or work_units tables.
// - NEVER enters a Work Unit retry loop.
// - Mints a short-lived scoped sim_data_* token restricted strictly to target dataset_digest (if present).
// - Enforces deadline_ms via injected Clock; late responses arriving after deadline are silently dropped.
// - Fails immediately with ErrValidationNodeOffline if the target Judge Node disconnects mid-flight.
func (s *Service) ValidateProblem(ctx context.Context, in ValidateProblemInput) (ValidateProblemResult, error) {
	deadline := in.Deadline
	if deadline <= 0 {
		deadline = DefaultValidateDeadline
	}
	if deadline > MaxValidateDeadline {
		deadline = MaxValidateDeadline
	}

	nodeSnap, ok := s.selectValidationNode(in.PluginID, in.PluginVersion, in.RequiredCapabilities)
	if !ok {
		return ValidateProblemResult{}, ErrNoEligibleValidationNode
	}

	started := s.clk.Now().UTC()
	reqID := uuidv7.NewAt(started).String()
	deadlineAt := started.Add(deadline)

	// Mint short-lived scoped sim_data_* token restricted strictly to target dataset_digest (no cross-problem browsing).
	var dataToken, dataBaseURL string
	s.hub.mu.RLock()
	tokenIssuer := s.hub.dataTokenIssuer
	urlFn := s.hub.dataBaseURLFn
	s.hub.mu.RUnlock()

	if urlFn != nil {
		dataBaseURL = urlFn()
	}
	if in.DatasetDigest != "" && tokenIssuer != nil {
		// The pending request imposes the deadline. One second allows for token timestamp rounding.
		tok, err := tokenIssuer(nodeSnap.NodeID.String(), reqID, in.DatasetDigest, deadline+time.Second)
		if err != nil {
			return ValidateProblemResult{}, fmt.Errorf("mint scoped data token for ValidateProblem: %w", err)
		}
		dataToken = tok
	}

	pending := &pendingValidation{
		deadline: deadlineAt,
		ch:       make(chan pendingValidationOutcome, 1),
	}

	s.hub.mu.Lock()
	pending.session = s.hub.sessions[nodeSnap.NodeID]
	if pending.session == nil || !pending.session.ready || pending.session.ctx.Err() != nil {
		s.hub.mu.Unlock()
		return ValidateProblemResult{}, ErrValidationNodeOffline
	}
	// Recheck the selected session; its plugin inventory or Credit can change while minting.
	session := pending.session
	routing := LiveNodeSnapshot{
		Draining: session.adminDraining || session.nodeDraining, DiskRedline: session.telemetry.GetDiskRedline(),
		Plugins: session.plugins, Capabilities: session.capabilities, AvailableCredits: session.availableCredits,
	}
	if routing.AvailableCredits.GetLightweightSlots() < 1 ||
		!routing.EligibleForPlugin(in.PluginID, PluginVersionConstraint(in.PluginVersion), in.RequiredCapabilities) {
		s.hub.mu.Unlock()
		return ValidateProblemResult{}, ErrNoEligibleValidationNode
	}
	s.hub.pendingValidations[reqID] = pending
	s.hub.mu.Unlock()

	defer func() {
		s.hub.mu.Lock()
		delete(s.hub.pendingValidations, reqID)
		s.hub.mu.Unlock()
	}()

	dispatchMsg := &simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_ValidateReq{
			ValidateReq: &simulsysv1.DispatchValidateProblem{
				ValidationRequestId: reqID,
				PluginId:            in.PluginID,
				PluginVersion:       in.PluginVersion,
				ProblemConfigJson:   append([]byte(nil), in.ProblemConfigJSON...),
				DatasetDigest:       in.DatasetDigest,
				DeadlineMs:          deadline.Milliseconds(),
				DataAccessToken:     dataToken,
				DataBaseUrl:         dataBaseURL,
			},
		},
	}

	// Register the deadline timer BEFORE dispatching over gRPC so deterministic FakeClock
	// advances triggered upon node receipt always observe this timer!
	timer := s.clk.NewTimer(deadlineAt.Sub(s.clk.Now()))
	defer timer.Stop()

	if err := s.SendToNode(nodeSnap.NodeID, dispatchMsg); err != nil {
		return ValidateProblemResult{}, fmt.Errorf("%w: %v", ErrValidationNodeOffline, err)
	}

	select {
	case outcome := <-pending.ch:
		result := ValidateProblemResult{ValidationRequestID: reqID, NodeID: nodeSnap.NodeID}
		if outcome.err != nil {
			return result, outcome.err
		}
		if !s.clk.Now().Before(deadlineAt) {
			return result, ErrValidationTimeout
		}
		result.Response = outcome.resp
		return result, nil

	case <-timer.C():
		return ValidateProblemResult{ValidationRequestID: reqID, NodeID: nodeSnap.NodeID}, ErrValidationTimeout

	case <-ctx.Done():
		return ValidateProblemResult{ValidationRequestID: reqID, NodeID: nodeSnap.NodeID}, ctx.Err()
	}
}

// selectValidationNode finds an online, non-draining, non-redline Judge Node with >= 1 lightweight Credit
// whose enabled plugins satisfy (pluginID, ^major.minor.0) with non-open circuit and all requiredCapabilities.
func (s *Service) selectValidationNode(pluginID, pluginVersion string, requiredCapabilities []string) (LiveNodeSnapshot, bool) {
	snaps := s.OnlineNodes()
	constraint := PluginVersionConstraint(pluginVersion)

	var best LiveNodeSnapshot
	found := false

	for _, sn := range snaps {
		if sn.AvailableCredits.GetLightweightSlots() < 1 || !sn.EligibleForPlugin(pluginID, constraint, requiredCapabilities) {
			continue
		}
		if !found || sn.AvailableCredits.GetLightweightSlots() > best.AvailableCredits.GetLightweightSlots() {
			best = sn
			found = true
		}
	}
	return best, found
}

// PluginVersionConstraint uses the dispatch-compatible caret constraint for a frozen version.
func PluginVersionConstraint(version string) string {
	version = strings.TrimSpace(version)
	if caret, err := semver.CaretConstraint(version); err == nil {
		return caret
	}
	return version
}

// EligibleForPlugin is the hard plugin and capability gate shared by problem validation and Work Units.
func (sn LiveNodeSnapshot) EligibleForPlugin(pluginID, constraint string, required []string) bool {
	return !sn.Draining && !sn.DiskRedline &&
		nodeHasHealthyPlugin(sn.Plugins, pluginID, constraint) && nodeSatisfiesAllCapabilities(sn.Capabilities, required)
}

func nodeHasHealthyPlugin(plugins []*simulsysv1.PluginInfo, pluginID, constraint string) bool {
	for _, p := range plugins {
		if p.GetPluginId() != pluginID {
			continue
		}
		if strings.EqualFold(p.GetCircuitState(), "open") {
			continue
		}
		if ok, err := semver.Matches(constraint, p.GetVersion()); err == nil && ok {
			return true
		}
	}
	return false
}

func nodeSatisfiesAllCapabilities(nodeCaps, required []string) bool {
	for _, req := range required {
		if !semver.NodeSatisfiesCapability(nodeCaps, req) {
			return false
		}
	}
	return true
}

// ValidationDataActive is true only while this node's exact validation request is pending.
func (s *Service) ValidationDataActive(nodeID uuid.UUID, requestID string) bool {
	s.hub.mu.RLock()
	defer s.hub.mu.RUnlock()
	pending := s.hub.pendingValidations[requestID]
	return pending != nil && pending.session.nodeID == nodeID &&
		s.hub.sessions[nodeID] == pending.session && pending.session.ctx.Err() == nil &&
		s.clk.Now().Before(pending.deadline)
}

func (s *Service) deliverValidateResponse(sess *nodeSession, resp *simulsysv1.ValidateProblemResponse) {
	reqID := resp.GetValidationRequestId()
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	pending := s.hub.pendingValidations[reqID]
	if pending == nil || pending.session != sess || sess.ctx.Err() != nil || s.hub.sessions[sess.nodeID] != sess {
		return
	}
	delete(s.hub.pendingValidations, reqID)
	if !s.clk.Now().Before(pending.deadline) {
		pending.ch <- pendingValidationOutcome{err: ErrValidationTimeout}
		return
	}
	pending.ch <- pendingValidationOutcome{resp: resp}
}

func (h *nodeHub) failPendingValidationsLocked(sess *nodeSession) {
	for reqID, pending := range h.pendingValidations {
		if pending.session == sess {
			delete(h.pendingValidations, reqID)
			pending.ch <- pendingValidationOutcome{err: ErrValidationNodeOffline}
		}
	}
}
