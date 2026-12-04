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

// ValidateProblemInput specifies an independent FP-1 ValidateProblem dispatch over NodeControlService.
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
	nodeID uuid.UUID
	ch     chan pendingValidationOutcome
}

type pendingValidationOutcome struct {
	resp *simulsysv1.ValidateProblemResponse
	err  error
}

// DatasetTokenIssuer mints short-lived scoped sim_data_* tokens bound strictly to a node and dataset_digest.
type DatasetTokenIssuer interface {
	IssueDatasetReadToken(nodeID, datasetDigest string, ttl time.Duration) (string, error)
}

// DatasetTokenIssuerFunc adapts a function to DatasetTokenIssuer.
type DatasetTokenIssuerFunc func(nodeID, datasetDigest string, ttl time.Duration) (string, error)

func (f DatasetTokenIssuerFunc) IssueDatasetReadToken(nodeID, datasetDigest string, ttl time.Duration) (string, error) {
	return f(nodeID, datasetDigest, ttl)
}

// SetDataAccessConfig configures scoped sim_data_* token minting and base URL for ValidateProblem & WorkUnit dispatches.
func (s *Service) SetDataAccessConfig(issuer DatasetTokenIssuer, dataBaseURLFn func() string) {
	s.hub.mu.Lock()
	s.hub.dataTokenIssuer = issuer
	s.hub.dataBaseURLFn = dataBaseURLFn
	s.hub.mu.Unlock()
}

// ValidateProblem executes an independent FP-1 ValidateProblem request over the real NodeControlService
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

	reqID := uuidv7.NewAt(s.clk.Now().UTC()).String()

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
		tokTTL := deadline + 30*time.Second
		if tokTTL < time.Minute {
			tokTTL = time.Minute
		}
		tok, err := tokenIssuer.IssueDatasetReadToken(nodeSnap.NodeID.String(), in.DatasetDigest, tokTTL)
		if err != nil {
			return ValidateProblemResult{}, fmt.Errorf("mint scoped data token for ValidateProblem: %w", err)
		}
		dataToken = tok
	}

	pending := &pendingValidation{
		nodeID: nodeSnap.NodeID,
		ch:     make(chan pendingValidationOutcome, 1),
	}

	s.hub.mu.Lock()
	if s.hub.pendingValidations == nil {
		s.hub.pendingValidations = make(map[string]*pendingValidation)
	}
	s.hub.pendingValidations[reqID] = pending
	s.hub.mu.Unlock()

	cleanupPending := func() {
		s.hub.mu.Lock()
		delete(s.hub.pendingValidations, reqID)
		s.hub.mu.Unlock()
	}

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
	timer := s.clk.NewTimer(deadline)
	defer timer.Stop()

	if err := s.SendToNode(nodeSnap.NodeID, dispatchMsg); err != nil {
		cleanupPending()
		return ValidateProblemResult{}, fmt.Errorf("%w: %v", ErrValidationNodeOffline, err)
	}

	select {
	case outcome := <-pending.ch:
		cleanupPending()
		if outcome.err != nil {
			return ValidateProblemResult{ValidationRequestID: reqID, NodeID: nodeSnap.NodeID}, outcome.err
		}
		return ValidateProblemResult{
			ValidationRequestID: reqID,
			NodeID:              nodeSnap.NodeID,
			Response:            outcome.resp,
		}, nil

	case <-timer.C():
		// Remove pending entry immediately so any late response arriving after deadline is dropped and NEVER publishes!
		cleanupPending()
		return ValidateProblemResult{ValidationRequestID: reqID, NodeID: nodeSnap.NodeID}, ErrValidationTimeout

	case <-ctx.Done():
		cleanupPending()
		return ValidateProblemResult{ValidationRequestID: reqID, NodeID: nodeSnap.NodeID}, ctx.Err()
	}
}

// selectValidationNode finds an online, non-draining, non-redline Judge Node with >= 1 lightweight Credit
// whose enabled plugins satisfy (pluginID, ^major.minor.0) with non-open circuit and all requiredCapabilities.
func (s *Service) selectValidationNode(pluginID, pluginVersion string, requiredCapabilities []string) (LiveNodeSnapshot, bool) {
	snaps := s.OnlineNodes()
	constraint := pluginVersion
	if caret, err := semver.CaretConstraint(pluginVersion); err == nil {
		constraint = caret
	}

	var best LiveNodeSnapshot
	found := false

	for _, sn := range snaps {
		if sn.Draining || sn.DiskRedline {
			continue
		}
		if sn.AvailableCredits == nil || sn.AvailableCredits.GetLightweightSlots() < 1 {
			continue
		}
		if !nodeHasHealthyPlugin(sn.Plugins, pluginID, constraint) {
			continue
		}
		if !nodeSatisfiesAllCapabilities(sn.Capabilities, requiredCapabilities) {
			continue
		}
		if !found || sn.AvailableCredits.GetLightweightSlots() > best.AvailableCredits.GetLightweightSlots() {
			best = sn
			found = true
		}
	}
	return best, found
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

func (s *Service) deliverValidateResponse(nodeID uuid.UUID, resp *simulsysv1.ValidateProblemResponse) {
	if resp == nil {
		return
	}
	reqID := resp.GetValidationRequestId()
	if reqID == "" {
		return
	}
	s.hub.mu.Lock()
	pv, ok := s.hub.pendingValidations[reqID]
	if ok && pv.nodeID == nodeID {
		delete(s.hub.pendingValidations, reqID)
	} else {
		ok = false
	}
	s.hub.mu.Unlock()

	if ok {
		select {
		case pv.ch <- pendingValidationOutcome{resp: resp}:
		default:
		}
	}
}

func (s *Service) failPendingValidationsForNode(nodeID uuid.UUID) {
	s.hub.mu.Lock()
	var toFail []*pendingValidation
	for reqID, pv := range s.hub.pendingValidations {
		if pv.nodeID == nodeID {
			toFail = append(toFail, pv)
			delete(s.hub.pendingValidations, reqID)
		}
	}
	s.hub.mu.Unlock()

	for _, pv := range toFail {
		select {
		case pv.ch <- pendingValidationOutcome{err: ErrValidationNodeOffline}:
		default:
		}
	}
}
