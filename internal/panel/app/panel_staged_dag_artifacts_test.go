package app_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/klauspost/compress/zstd"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/testkit"
)

func putNodeBlobHTTP(t *testing.T, dispatch *simulsysv1.DispatchWorkUnit, nodeID string, data []byte, mediaType string) (int, string) {
	t.Helper()
	digest := testSHA256(data)
	url := dispatch.GetDataBaseUrl() + "/data/v1/nodes/" + nodeID + "/blobs/" + digest
	resp := doRawDataReq(t, http.MethodPut, url, data, map[string]string{
		"Authorization":    "Bearer " + dispatch.GetDataAccessToken(),
		"Content-Type":     mediaType,
		"X-Content-Length": strconv.Itoa(len(data)),
	}, nil)
	defer resp.Body.Close()
	return resp.StatusCode, digest
}

func TestPanel_StagedDAG_DataPlaneQuotas_PerPurposeValidation_And24hGCAllTerminalStates(t *testing.T) {
	// Configure tight quotas where MaxIntermediateArtifact > MaxReportAttachment to prove
	// the old 64MB/MaxReportAttachment hard clamp is lifted for ExecuteUnit uploads while
	// report_attachment remains strictly capped, and cumulative per-evaluation intermediate cap is enforced.
	quotas := blobstore.Quotas{
		MaxDatasetFiles:                5000,
		MaxDatasetTotalBytes:           2 * 1024 * 1024 * 1024,
		MaxSubmissionAttachment:        1024,
		MaxReportAttachment:            256,
		MaxIntermediateArtifact:        600,
		MaxEvaluationIntermediateTotal: 900,
	}
	h := testkit.NewPanelHarness(t,
		testkit.WithPanelOptions(app.WithBlobQuotas(quotas)),
		testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
			cfg.DisableBackgroundGC = true
		}),
	)
	ctx := context.Background()
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Register staged_dag plugin manifest.
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": probeStagedManifest("1.0.0"),
		"enabled":  true,
	}), http.StatusCreated)

	dispatches := make(chan *simulsysv1.DispatchWorkUnit, 16)
	acks := make(chan *simulsysv1.WorkUnitAck, 16)
	node := h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:     "artifact-quota-fault-node",
		Capabilities: []string{"plugin:" + probeStagedPluginID + "@^1.0"},
		Plugins: []*simulsysv1.PluginInfo{{
			PluginId:         probeStagedPluginID,
			Version:          "1.0.0",
			PluginApiVersion: "v1",
			ExecutionMode:    "staged_dag",
			CircuitState:     "closed",
		}},
		TotalCapacity: &simulsysv1.PoolCapacity{LightweightSlots: 4, IsolatedSingleSlots: 2, IsolatedSingleMemoryMb: 1024},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) {
			dispatches <- req
		},
		OnWorkUnitAck: func(ack *simulsysv1.WorkUnitAck) {
			acks <- ack
		},
	})
	nodeIDStr := node.NodeID().String()

	// Create & publish a staged_dag problem with a dataset so we can verify dataset blobs survive GC.
	created := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Artifact Quota & GC Test", "visibility": "public",
		"plugin_id": probeStagedPluginID, "plugin_version": "1.0.0",
		"draft_config": map[string]any{"expected": "ok"},
	}), http.StatusCreated)
	problemID := created["problem"].(map[string]any)["id"].(string)
	dsResp := scheduleJSON(t, doRawDataReq(t, http.MethodPost, h.BaseURL()+"/api/v1/problems/"+problemID+"/dataset",
		buildTestTar(t, map[string]string{"1.in": "dataset-keep-alive"}), map[string]string{
			httpapi.CSRFHeaderName: admin.CSRFToken, "Content-Type": "application/x-tar",
		}, []*http.Cookie{admin.SessionCookie}), http.StatusCreated)
	datasetDigest := dsResp["dataset_digest"].(string)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/publish", nil), http.StatusCreated)

	var seq int64
	sendCompleted := func(comp *simulsysv1.WorkUnitCompleted) *simulsysv1.WorkUnitAck {
		seq++
		comp.SeqNo = seq
		if err := node.Send(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_Completed{Completed: comp},
		}); err != nil {
			t.Fatalf("send WorkUnitCompleted: %v", err)
		}
		select {
		case ack := <-acks:
			return ack
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for WorkUnitAck")
			return nil
		}
	}

	submitAndPlan := func(plan stageddag.ExecutionPlan) (string, *simulsysv1.DispatchWorkUnit) {
		subResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/submissions", map[string]any{
			"answer_payload": map[string]any{"schema_version": "1.0", "content": map[string]any{"code": "ok"}},
		}), http.StatusCreated)
		evalID := subResp["evaluation"].(map[string]any)["id"].(string)
		planDispatch := scheduleReceive(t, dispatches)
		if planDispatch.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN {
			t.Fatalf("expected PLAN dispatch, got %v", planDispatch.GetKind())
		}
		planJSON, _ := json.Marshal(plan)
		ack := sendCompleted(&simulsysv1.WorkUnitCompleted{
			LeaseId:           planDispatch.GetLeaseId(),
			WorkUnitId:        planDispatch.GetWorkUnitId(),
			AttemptNo:         planDispatch.GetAttemptNo(),
			Succeeded:         true,
			UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			ExecutionPlanJson: planJSON,
		})
		if ack.GetStatus() != simulsysv1.AckStatus_ACK_STATUS_ACCEPTED {
			t.Fatalf("expected plan ACK ACCEPTED, got %v", ack.GetStatus())
		}
		return evalID, scheduleReceive(t, dispatches)
	}

	twoStagePlan := stageddag.ExecutionPlan{
		Stages: []stageddag.StageSpec{
			{
				StageID: "s1", Kind: "compile",
				Units: []stageddag.StageUnitSpec{{UnitID: "u1", ExecutionClass: stageddag.ExecutionClassLightweight}},
			},
			{
				StageID: "s2", Kind: "run", DependsOn: []string{"s1"}, GatePolicy: stageddag.GatePolicyAllUnitsPassed,
				Units: []stageddag.StageUnitSpec{{
					UnitID: "u2", ExecutionClass: stageddag.ExecutionClassLightweight,
					InputArtifacts: map[string]stageddag.ArtifactInputSpec{
						"art": {FromStage: "s1", FromUnit: "u1", OutputName: "out"},
					},
				}},
			},
		},
	}

	// Case 1: Upload intermediate > MaxReportAttachment (400B > 256B, <= 600B) MUST succeed on data plane AND commit!
	// Also upload a small permanent report_attachment (100B <= 256B) in Aggregate and verify 24h GC behavior on Completed.
	evalCompleted, u1 := submitAndPlan(twoStagePlan)
	interm1Bytes := bytes.Repeat([]byte("I"), 400)
	status, interm1SHA := putNodeBlobHTTP(t, u1, nodeIDStr, interm1Bytes, "application/octet-stream")
	if status != http.StatusCreated {
		t.Fatalf("expected 201 for 400B intermediate upload (>256B report cap, <=600B intermediate cap), got %d", status)
	}
	interm1Ref := &simulsysv1.ArtifactRef{
		ArtifactId: uuid.NewString(), Name: "build.bin", Sha256: interm1SHA, SizeBytes: 400,
		Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN, MediaType: "application/octet-stream",
	}
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: u1.GetLeaseId(), WorkUnitId: u1.GetWorkUnitId(), AttemptNo: u1.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson: []byte(`{"ok":true}`),
		NamedOutputs:   map[string]*simulsysv1.ArtifactRef{"out": interm1Ref},
	})

	// While Evaluation is still Running, intermediate_artifact ref MUST exist with expires_at == NULL.
	refsRunning, err := h.Panel.BlobService().Store().ListReferencesByOwner(ctx, store.BlobOwnerIntermediateArtifact, evalCompleted)
	if err != nil || len(refsRunning) != 1 || refsRunning[0].BlobSHA256 != interm1SHA {
		t.Fatalf("expected 1 intermediate_artifact ref while running, got %+v err=%v", refsRunning, err)
	}
	if refsRunning[0].ExpiresAt != nil {
		t.Fatalf("expected expires_at == nil while evaluation is still Running, got %v", refsRunning[0].ExpiresAt)
	}

	// Complete u2 (no new artifact), then Aggregate exports a permanent report_attachment (100B).
	u2 := scheduleReceive(t, dispatches)
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: u2.GetLeaseId(), WorkUnitId: u2.GetWorkUnitId(), AttemptNo: u2.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{"ok":true}`),
	})
	agg := scheduleReceive(t, dispatches)
	reportAttachBytes := bytes.Repeat([]byte("R"), 100)
	status, reportAttachSHA := putNodeBlobHTTP(t, agg, nodeIDStr, reportAttachBytes, "text/plain")
	if status != http.StatusCreated {
		t.Fatalf("expected 201 for 100B report_attachment, got %d", status)
	}
	verdict := gradereport.VerdictAccepted
	score := 1.0
	repJSON, _ := json.Marshal(gradereport.GradeReport{
		Verdict: &verdict, NormalizedScore: &score, Summary: "done",
		Artifacts: []gradereport.ArtifactRefReport{{
			Name: "summary.txt", SHA256: reportAttachSHA, SizeBytes: 100, Kind: "blob",
			Purpose: store.BlobOwnerReportAttachment, Visibility: store.BlobVisibilityPublic, MediaType: "text/plain",
		}},
	})
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: agg.GetLeaseId(), WorkUnitId: agg.GetWorkUnitId(), AttemptNo: agg.GetAttemptNo(),
		Succeeded: true, CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: repJSON,
		ExportedArtifacts: []*simulsysv1.ArtifactRef{{
			ArtifactId: uuid.NewString(), Name: "summary.txt", Sha256: reportAttachSHA, SizeBytes: 100,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT,
			Visibility: simulsysv1.Visibility_VISIBILITY_PUBLIC, MediaType: "text/plain",
		}},
	})
	evCompleted := waitEvaluationTerminal(t, admin, evalCompleted)
	if evCompleted["status"] != "Completed" {
		t.Fatalf("expected Completed, got %+v", evCompleted)
	}
	// After Completed, expires_at MUST be set to finished_at + 24h!
	refsDone, err := h.Panel.BlobService().Store().ListReferencesByOwner(ctx, store.BlobOwnerIntermediateArtifact, evalCompleted)
	if err != nil || len(refsDone) != 1 || refsDone[0].ExpiresAt == nil {
		t.Fatalf("expected expires_at set on Completed, got %+v err=%v", refsDone, err)
	}

	// Case 2: Evaluation entering AwaitingReview also sets expires_at = finished_at + 24h.
	evalReview, r1 := submitAndPlan(twoStagePlan)
	intermReviewBytes := bytes.Repeat([]byte("V"), 320)
	_, intermReviewSHA := putNodeBlobHTTP(t, r1, nodeIDStr, intermReviewBytes, "application/octet-stream")
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: r1.GetLeaseId(), WorkUnitId: r1.GetWorkUnitId(), AttemptNo: r1.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`),
		NamedOutputs: map[string]*simulsysv1.ArtifactRef{"out": {
			ArtifactId: uuid.NewString(), Name: "review.bin", Sha256: intermReviewSHA, SizeBytes: 320,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
			Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
		}},
	})
	r2 := scheduleReceive(t, dispatches)
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: r2.GetLeaseId(), WorkUnitId: r2.GetWorkUnitId(), AttemptNo: r2.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`),
	})
	rAgg := scheduleReceive(t, dispatches)
	reviewRepJSON, _ := json.Marshal(gradereport.GradeReport{Summary: "awaiting review"})
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: rAgg.GetLeaseId(), WorkUnitId: rAgg.GetWorkUnitId(), AttemptNo: rAgg.GetAttemptNo(),
		Succeeded: true, CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW,
		GradeReportJson: reviewRepJSON,
	})
	evReview := waitEvaluationTerminal(t, admin, evalReview)
	if evReview["status"] != "AwaitingReview" {
		t.Fatalf("expected AwaitingReview, got %+v", evReview)
	}

	// Case 3: Evaluation entering Failed (cumulative intermediate > 900B: 500B + 500B = 1000B -> INVALID_ARTIFACT_REF!)
	// must fail with INVALID_ARTIFACT_REF AND set expires_at = finished_at + 24h on stage 1's intermediate ref!
	evalFailed, f1 := submitAndPlan(twoStagePlan)
	intermFail1Bytes := bytes.Repeat([]byte("F"), 500)
	_, intermFail1SHA := putNodeBlobHTTP(t, f1, nodeIDStr, intermFail1Bytes, "application/octet-stream")
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: f1.GetLeaseId(), WorkUnitId: f1.GetWorkUnitId(), AttemptNo: f1.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`),
		NamedOutputs: map[string]*simulsysv1.ArtifactRef{"out": {
			ArtifactId: uuid.NewString(), Name: "f1.bin", Sha256: intermFail1SHA, SizeBytes: 500,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
			Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
		}},
	})
	f2 := scheduleReceive(t, dispatches)
	intermFail2Bytes := bytes.Repeat([]byte("G"), 500)
	_, intermFail2SHA := putNodeBlobHTTP(t, f2, nodeIDStr, intermFail2Bytes, "application/octet-stream")
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: f2.GetLeaseId(), WorkUnitId: f2.GetWorkUnitId(), AttemptNo: f2.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`),
		ExportedArtifacts: []*simulsysv1.ArtifactRef{{
			ArtifactId: uuid.NewString(), Name: "f2.bin", Sha256: intermFail2SHA, SizeBytes: 500,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
			Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
		}},
	})
	evFailed := waitEvaluationTerminal(t, admin, evalFailed)
	if evFailed["status"] != "Failed" {
		t.Fatalf("expected Failed on cumulative intermediate quota exceeded, got %+v", evFailed)
	}
	if diag, ok := evFailed["diagnostic_summary"].(map[string]any); !ok || diag["error_category"] != "INVALID_ARTIFACT_REF" {
		t.Fatalf("expected INVALID_ARTIFACT_REF diagnostic, got %+v", evFailed["diagnostic_summary"])
	}

	// Case 4: Oversized report_attachment declared in ExecuteUnit (300B > 256B) -> INVALID_ARTIFACT_REF!
	evalBadReport, br1 := submitAndPlan(twoStagePlan)
	bigReportBytes := bytes.Repeat([]byte("B"), 300)
	status, bigReportSHA := putNodeBlobHTTP(t, br1, nodeIDStr, bigReportBytes, "text/plain")
	if status != http.StatusCreated {
		t.Fatalf("expected 300B upload allowed on execute_unit data plane (<=600B), got %d", status)
	}
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: br1.GetLeaseId(), WorkUnitId: br1.GetWorkUnitId(), AttemptNo: br1.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`),
		ExportedArtifacts: []*simulsysv1.ArtifactRef{{
			ArtifactId: uuid.NewString(), Name: "too_big.log", Sha256: bigReportSHA, SizeBytes: 300,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT,
			Visibility: simulsysv1.Visibility_VISIBILITY_PUBLIC,
		}},
	})
	evBadReport := waitEvaluationTerminal(t, admin, evalBadReport)
	if evBadReport["status"] != "Failed" {
		t.Fatalf("expected Failed for report_attachment > MaxReportAttachment, got %+v", evBadReport)
	}
	if diag, ok := evBadReport["diagnostic_summary"].(map[string]any); !ok || diag["error_category"] != "INVALID_ARTIFACT_REF" {
		t.Fatalf("expected INVALID_ARTIFACT_REF for oversized report_attachment, got %+v", evBadReport["diagnostic_summary"])
	}

	// Case 5: Forged/un-uploaded SHA-256 (uploaded by a different lease!) -> INVALID_ARTIFACT_REF!
	evalForged, fg1 := submitAndPlan(twoStagePlan)
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: fg1.GetLeaseId(), WorkUnitId: fg1.GetWorkUnitId(), AttemptNo: fg1.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`),
		NamedOutputs: map[string]*simulsysv1.ArtifactRef{"out": {
			ArtifactId: uuid.NewString(), Name: "stolen.bin", Sha256: interm1SHA, SizeBytes: 400,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
			Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
		}},
	})
	evForged := waitEvaluationTerminal(t, admin, evalForged)
	if evForged["status"] != "Failed" {
		t.Fatalf("expected Failed for forged digest not uploaded by active lease, got %+v", evForged)
	}
	if diag, ok := evForged["diagnostic_summary"].(map[string]any); !ok || diag["error_category"] != "INVALID_ARTIFACT_REF" {
		t.Fatalf("expected INVALID_ARTIFACT_REF for forged digest, got %+v", evForged["diagnostic_summary"])
	}

	// Case 6: Evaluation entering Canceled also sets expires_at = finished_at + 24h on its intermediate ref!
	evalCanceled, c1 := submitAndPlan(twoStagePlan)
	intermCancelBytes := bytes.Repeat([]byte("C"), 310)
	_, intermCancelSHA := putNodeBlobHTTP(t, c1, nodeIDStr, intermCancelBytes, "application/octet-stream")
	sendCompleted(&simulsysv1.WorkUnitCompleted{
		LeaseId: c1.GetLeaseId(), WorkUnitId: c1.GetWorkUnitId(), AttemptNo: c1.GetAttemptNo(),
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`),
		NamedOutputs: map[string]*simulsysv1.ArtifactRef{"out": {
			ArtifactId: uuid.NewString(), Name: "cancel.bin", Sha256: intermCancelSHA, SizeBytes: 310,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
			Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
		}},
	})
	_ = scheduleReceive(t, dispatches) // u2 dispatched
	cancelResp := admin.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+evalCanceled+"/cancel", nil)
	cancelResp.Body.Close()
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("cancel eval: status %d", cancelResp.StatusCode)
	}
	evCanceled := waitEvaluationTerminal(t, admin, evalCanceled)
	if evCanceled["status"] != "Canceled" {
		t.Fatalf("expected Canceled, got %+v", evCanceled)
	}

	// Verify virtual Clock GC:
	// At +23h59m: ALL 4 terminal evaluations' intermediate artifacts MUST STILL BE PROTECTED!
	h.Clock.Advance(23*time.Hour + 59*time.Minute)
	if _, err := h.Panel.BlobGC().RunSweep(ctx); err != nil {
		t.Fatalf("RunSweep at 23h59m: %v", err)
	}
	for label, sha := range map[string]string{
		"completed_interm": interm1SHA,
		"review_interm":    intermReviewSHA,
		"failed_interm":    intermFail1SHA,
		"canceled_interm":  intermCancelSHA,
	} {
		if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, sha); err != nil {
			t.Fatalf("expected %s (%s) protected at 23h59m, got err=%v", label, sha, err)
		}
	}

	// At +24h01m: ALL 4 intermediate artifacts MUST be physically collected by two-phase Mark-and-Sweep GC,
	// while permanent report_attachment and dataset_manifest MUST survive untouched!
	h.Clock.Advance(2 * time.Minute)
	if _, err := h.Panel.BlobGC().RunSweep(ctx); err != nil {
		t.Fatalf("RunSweep at 24h01m: %v", err)
	}
	for label, sha := range map[string]string{
		"completed_interm": interm1SHA,
		"review_interm":    intermReviewSHA,
		"failed_interm":    intermFail1SHA,
		"canceled_interm":  intermCancelSHA,
	} {
		if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, sha); !errors.Is(err, blobstore.ErrNotFound) {
			t.Fatalf("expected %s (%s) DB row swept after 24h, got err=%v", label, sha, err)
		}
		if _, err := h.Panel.BlobService().Backend().Stat(ctx, sha); !errors.Is(err, blobstore.ErrNotFound) {
			t.Fatalf("expected %s (%s) disk file swept after 24h, got err=%v", label, sha, err)
		}
	}
	if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, reportAttachSHA); err != nil {
		t.Fatalf("expected permanent report_attachment alive after 24h GC, got %v", err)
	}
	if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, datasetDigest); err != nil {
		t.Fatalf("expected permanent dataset manifest alive after 24h GC, got %v", err)
	}
}

type crossNodeArtifactPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer

	nodeID string
	nodeFn func() *nodeapp.JudgeNode

	otherSubAttachSHA   string
	otherDatasetDigest  string
	otherDatasetBlobSHA string

	mu                   sync.Mutex
	extraIntermSHA       string
	exportedIntermSHAs   []string
	exportedReportRef    *simulsysv1.ArtifactRef
	buildRanOnNode       string
	runRanOnNode         string
	aggregateRan         bool
	aggregateArtifactCnt int
	assertErr            error
}

func (p *crossNodeArtifactPlugin) PluginID() string           { return probeStagedPluginID }
func (p *crossNodeArtifactPlugin) Version() string            { return "1.0.0" }
func (p *crossNodeArtifactPlugin) PluginAPIVersion() string   { return "v1" }
func (p *crossNodeArtifactPlugin) ExecutionMode() string      { return "staged_dag" }
func (p *crossNodeArtifactPlugin) BaseCapabilities() []string { return []string{"plugin:" + probeStagedPluginID + "@^1.0"} }

func (p *crossNodeArtifactPlugin) ValidateProblem(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
}

func (p *crossNodeArtifactPlugin) Plan(_ context.Context, _ *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	plan := stageddag.ExecutionPlan{
		Stages: []stageddag.StageSpec{
			{
				StageID:              "build",
				Kind:                 "compile",
				RequiredCapabilities: []string{"role:builder"},
				Units: []stageddag.StageUnitSpec{
					{
						UnitID:         "compile",
						ExecutionClass: stageddag.ExecutionClassLightweight,
						UnitPayload:    json.RawMessage(`{"step":"build"}`),
					},
				},
			},
			{
				StageID:              "run",
				Kind:                 "execute",
				DependsOn:            []string{"build"},
				GatePolicy:           stageddag.GatePolicyAllUnitsPassed,
				RequiredCapabilities: []string{"role:runner"},
				Units: []stageddag.StageUnitSpec{
					{
						UnitID:         "exec",
						ExecutionClass: stageddag.ExecutionClassLightweight,
						InputArtifacts: map[string]stageddag.ArtifactInputSpec{
							"binary": {FromStage: "build", FromUnit: "compile", OutputName: "bin"},
							"bundle": {FromStage: "build", FromUnit: "compile", OutputName: "bundle"},
						},
						UnitPayload: json.RawMessage(`{"step":"run"}`),
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(plan)
	return &simulsysv1.PlanResponse{ExecutionPlanJson: raw}, nil
}

func (p *crossNodeArtifactPlugin) recordErr(err error) {
	p.mu.Lock()
	if p.assertErr == nil {
		p.assertErr = err
	}
	p.mu.Unlock()
}

func (p *crossNodeArtifactPlugin) ExecuteUnit(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	node := p.nodeFn()
	hostBroker := node.Broker()

	if req.GetStageId() == "build" {
		// Create single-file blob, nested directory archive, and an undeclared extra blob.
		binPath := filepath.Join(req.GetTaskWorkDir(), "compiled.bin")
		if err := os.WriteFile(binPath, []byte("compiled-binary-payload-v1"), 0o644); err != nil {
			return nil, err
		}
		bundleDir := filepath.Join(req.GetTaskWorkDir(), "out_bundle")
		if err := os.MkdirAll(filepath.Join(bundleDir, "sub"), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(bundleDir, "config.json"), []byte(`{"mode":"fast"}`), 0o644); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(bundleDir, "sub", "weights.dat"), []byte("weights-42"), 0o644); err != nil {
			return nil, err
		}
		extraPath := filepath.Join(req.GetTaskWorkDir(), "extra.bin")
		if err := os.WriteFile(extraPath, []byte("undeclared-extra-secret"), 0o644); err != nil {
			return nil, err
		}

		binExp, err := hostBroker.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
			TaskToken: req.GetTaskToken(), Name: "compiled.bin", SourcePath: binPath,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		})
		if err != nil {
			return nil, err
		}
		bundleExp, err := hostBroker.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
			TaskToken: req.GetTaskToken(), Name: "out_bundle.tar.zst", SourcePath: bundleDir,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		})
		if err != nil {
			return nil, err
		}
		extraExp, err := hostBroker.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
			TaskToken: req.GetTaskToken(), Name: "extra.bin", SourcePath: extraPath,
			Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		})
		if err != nil {
			return nil, err
		}

		p.mu.Lock()
		p.buildRanOnNode = p.nodeID
		p.extraIntermSHA = extraExp.GetArtifact().GetSha256()
		p.exportedIntermSHAs = []string{
			binExp.GetArtifact().GetSha256(),
			bundleExp.GetArtifact().GetSha256(),
			extraExp.GetArtifact().GetSha256(),
		}
		p.mu.Unlock()

		return &simulsysv1.ExecuteUnitResponse{
			UnitOutcome:    simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson: []byte(`{"built":true}`),
			NamedOutputs: map[string]*simulsysv1.ArtifactRef{
				"bin":          binExp.GetArtifact(),
				"bundle":       bundleExp.GetArtifact(),
				"secret_extra": extraExp.GetArtifact(),
			},
		}, nil
	}

	// Stage "run" executes on Node B (no shared volume -> forced HTTP materialization!).
	paths := req.GetResolvedInputPaths()
	binBytes, err := os.ReadFile(paths["binary"])
	if err != nil || string(binBytes) != "compiled-binary-payload-v1" {
		p.recordErr(errors.New("materialized binary mismatch: " + string(binBytes)))
		return nil, errors.New("materialized binary mismatch")
	}
	cfgBytes, err := os.ReadFile(filepath.Join(paths["bundle"], "config.json"))
	if err != nil || string(cfgBytes) != `{"mode":"fast"}` {
		p.recordErr(errors.New("materialized bundle/config.json mismatch"))
		return nil, errors.New("materialized bundle/config.json mismatch")
	}
	wBytes, err := os.ReadFile(filepath.Join(paths["bundle"], "sub", "weights.dat"))
	if err != nil || string(wBytes) != "weights-42" {
		p.recordErr(errors.New("materialized bundle/sub/weights.dat mismatch"))
		return nil, errors.New("materialized bundle/sub/weights.dat mismatch")
	}

	// Verify Node B's sim_data_ token gets 403 Forbidden for undeclared/cross-submission/cross-problem blobs!
	sess, ok := hostBroker.LookupArtifactSession(req.GetTaskToken())
	if !ok {
		p.recordErr(errors.New("missing task session on Node B"))
		return nil, errors.New("missing task session")
	}
	p.mu.Lock()
	extraSHA := p.extraIntermSHA
	p.mu.Unlock()
	forbiddenURLs := []string{
		sess.DataBaseURL + "/data/v1/nodes/" + sess.NodeID + "/blobs/" + p.otherSubAttachSHA,
		sess.DataBaseURL + "/data/v1/nodes/" + sess.NodeID + "/blobs/" + p.otherDatasetBlobSHA,
		sess.DataBaseURL + "/data/v1/datasets/" + p.otherDatasetDigest + "/manifest",
		sess.DataBaseURL + "/data/v1/nodes/" + sess.NodeID + "/blobs/" + extraSHA,
	}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, u := range forbiddenURLs {
		httpReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		httpReq.Header.Set("Authorization", "Bearer "+sess.DataAccessToken)
		resp, reqErr := client.Do(httpReq)
		if reqErr != nil {
			p.recordErr(reqErr)
			return nil, reqErr
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			err := errors.New("expected 403 Forbidden for " + u + ", got " + strconv.Itoa(resp.StatusCode))
			p.recordErr(err)
			return nil, err
		}
	}

	// Also export a permanent report_attachment over HTTP HEAD+PUT from Node B!
	logPath := filepath.Join(req.GetTaskWorkDir(), "run.log")
	if err := os.WriteFile(logPath, []byte("remote-run-report-log"), 0o644); err != nil {
		return nil, err
	}
	logExp, err := hostBroker.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken: req.GetTaskToken(), Name: "run.log", SourcePath: logPath,
		Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT,
		Visibility: simulsysv1.Visibility_VISIBILITY_PUBLIC, MediaType: "text/plain",
	})
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	p.runRanOnNode = p.nodeID
	p.exportedReportRef = logExp.GetArtifact()
	p.mu.Unlock()

	resJSON, _ := json.Marshal(map[string]any{
		"case_runs": []gradereport.CaseRunReport{
			{CaseID: "c1", Verdict: gradereport.VerdictAccepted, Visibility: store.BlobVisibilityPublic},
		},
	})
	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson:    resJSON,
		ExportedArtifacts: []*simulsysv1.ArtifactRef{logExp.GetArtifact()},
	}, nil
}

func (p *crossNodeArtifactPlugin) Aggregate(ctx context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	// FP-2: Zero downloads — inputs/ directory must NOT exist, and Aggregate's token must NOT grant download of intermediate blobs.
	if _, err := os.Stat(filepath.Join(req.GetTaskWorkDir(), "inputs")); !errors.Is(err, os.ErrNotExist) {
		p.recordErr(errors.New("Aggregate unexpectedly materialized inputs directory"))
		return nil, errors.New("Aggregate unexpectedly materialized inputs directory")
	}

	node := p.nodeFn()
	if sess, ok := node.Broker().LookupArtifactSession(req.GetTaskToken()); ok && len(req.GetArtifactRefs()) > 0 {
		u := sess.DataBaseURL + "/data/v1/nodes/" + sess.NodeID + "/blobs/" + req.GetArtifactRefs()[0].GetSha256()
		httpReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		httpReq.Header.Set("Authorization", "Bearer "+sess.DataAccessToken)
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(httpReq)
		if err != nil {
			p.recordErr(err)
			return nil, err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			err := errors.New("Aggregate token unexpectedly allowed intermediate blob download: " + strconv.Itoa(resp.StatusCode))
			p.recordErr(err)
			return nil, err
		}
	}

	p.mu.Lock()
	p.aggregateRan = true
	p.aggregateArtifactCnt = len(req.GetArtifactRefs())
	repRef := p.exportedReportRef
	p.mu.Unlock()

	verdict := gradereport.VerdictAccepted
	score := 1.0
	rep := gradereport.GradeReport{
		Verdict:         &verdict,
		NormalizedScore: &score,
		Summary:         "2-node cross-stage artifact transfer complete",
		Stages: []gradereport.StageReport{
			{
				StageID: "run", Kind: "execute", Verdict: gradereport.VerdictAccepted,
				CaseRuns: []gradereport.CaseRunReport{{CaseID: "c1", Verdict: gradereport.VerdictAccepted, Visibility: store.BlobVisibilityPublic}},
			},
		},
	}
	if repRef != nil {
		rep.Artifacts = []gradereport.ArtifactRefReport{{
			ArtifactID: repRef.GetArtifactId(),
			Name:       repRef.GetName(),
			SHA256:     repRef.GetSha256(),
			SizeBytes:  repRef.GetSizeBytes(),
			Kind:       "blob",
			Purpose:    store.BlobOwnerReportAttachment,
			Visibility: store.BlobVisibilityPublic,
			MediaType:  repRef.GetMediaType(),
		}}
	}
	raw, _ := json.Marshal(rep)
	return &simulsysv1.AggregateResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: raw,
	}, nil
}

func TestPanel_StagedDAG_TwoNodeCrossMachineArtifacts_ForbiddenAccess_AndZeroDownloadAggregate(t *testing.T) {
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.DisableBackgroundGC = true
	}))
	ctx := context.Background()
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Import another student & upload an unrelated attachment + unrelated problem dataset to test 403 isolation.
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "other_stu", "email": "other_stu@simulsys.local", "display_name": "Other Student", "password": "StudentPass123!", "global_role": "student"},
		},
	}), http.StatusCreated)
	otherStu := h.Login(t, "other_stu", "StudentPass123!")

	otherAttachResp := doRawDataReq(t, http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments",
		[]byte("other-student-private-attachment"),
		map[string]string{httpapi.CSRFHeaderName: otherStu.CSRFToken, "Content-Type": "text/plain"},
		[]*http.Cookie{otherStu.SessionCookie},
	)
	var otherAttach struct {
		SHA256 string `json:"sha256"`
	}
	_ = json.NewDecoder(otherAttachResp.Body).Decode(&otherAttach)
	otherAttachResp.Body.Close()
	if otherAttachResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload other student attachment: %d", otherAttachResp.StatusCode)
	}

	otherDS, err := h.Panel.BlobService().CreateDatasetFromFiles(ctx, []blobstore.DatasetFileInput{
		{Path: "secret.in", Mode: 0o644, Reader: bytes.NewReader([]byte("other-problem-secret-dataset"))},
	}, blobstore.DatasetOptions{OwnerType: store.BlobOwnerDatasetManifest})
	if err != nil {
		t.Fatalf("CreateDataset other: %v", err)
	}

	// Register staged_dag plugin manifest on Panel.
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": probeStagedManifest("1.0.0"),
		"enabled":  true,
	}), http.StatusCreated)

	// Shared state pointer so Node A & Node B plugins record assertions into one shared tracker.
	shared := &crossNodeArtifactPlugin{
		otherSubAttachSHA:   otherAttach.SHA256,
		otherDatasetDigest:  otherDS.DatasetDigest,
		otherDatasetBlobSHA: otherDS.Manifest.Entries[0].SHA256,
	}

	// Node A: has shared local staging & :ro blobs volume, role:builder.
	var nodeA *testkit.NodeHarness
	pluginA := &nodeScopedCrossPlugin{shared: shared, nodeLabel: "node-a-builder", nodeFn: func() *nodeapp.JudgeNode { return nodeA.Node }}
	regA := pluginhost.NewRegistry([]string{probeStagedPluginID})
	regA.RegisterAvailable(pluginA)
	nodeA = h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-a-builder"
		cfg.EnabledPlugins = []string{probeStagedPluginID}
		cfg.Capabilities = []string{"role:builder"}
		cfg.StagingDir = filepath.Join(h.StorageDir, "staging")
		cfg.BlobsDir = filepath.Join(h.StorageDir, "blobs")
		cfg.PoolCapacity = pool.Capacity{LightweightSlots: 4}
	}, nodeapp.WithPluginRegistry(regA))

	// Node B: NO shared local volume (forces HTTP GET download + HTTP HEAD/PUT upload!), role:runner.
	var nodeB *testkit.NodeHarness
	pluginB := &nodeScopedCrossPlugin{shared: shared, nodeLabel: "node-b-runner", nodeFn: func() *nodeapp.JudgeNode { return nodeB.Node }}
	regB := pluginhost.NewRegistry([]string{probeStagedPluginID})
	regB.RegisterAvailable(pluginB)
	nodeB = h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-b-runner"
		cfg.EnabledPlugins = []string{probeStagedPluginID}
		cfg.Capabilities = []string{"role:runner"}
		cfg.StagingDir = ""
		cfg.BlobsDir = ""
		cfg.PoolCapacity = pool.Capacity{LightweightSlots: 4}
	}, nodeapp.WithPluginRegistry(regB))

	// Create, publish, and submit.
	created := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Two-Node Cross-Stage Artifacts", "visibility": "public",
		"plugin_id": probeStagedPluginID, "plugin_version": "1.0.0",
		"draft_config": map[string]any{"expected": "ok"},
	}), http.StatusCreated)
	problemID := created["problem"].(map[string]any)["id"].(string)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/publish", nil), http.StatusCreated)

	subResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "1.0", "content": map[string]any{"code": "ok"}},
	}), http.StatusCreated)
	evalID := subResp["evaluation"].(map[string]any)["id"].(string)

	ev := waitEvaluationTerminal(t, admin, evalID)
	shared.mu.Lock()
	assertErr := shared.assertErr
	buildNode := shared.buildRanOnNode
	runNode := shared.runRanOnNode
	aggRan := shared.aggregateRan
	aggArts := shared.aggregateArtifactCnt
	intermSHAs := append([]string(nil), shared.exportedIntermSHAs...)
	reportRef := shared.exportedReportRef
	shared.mu.Unlock()

	if assertErr != nil {
		t.Fatalf("cross-node plugin assertion failed: %v", assertErr)
	}
	if ev["status"] != "Completed" || ev["verdict"] != "Accepted" {
		t.Fatalf("expected Completed/Accepted, got %+v", ev)
	}
	if buildNode != "node-a-builder" || runNode != "node-b-runner" {
		t.Fatalf("expected build on node-a-builder and run on node-b-runner, got build=%q run=%q", buildNode, runNode)
	}
	if !aggRan || aggArts != 3 {
		t.Fatalf("expected Aggregate ran with 3 metadata ArtifactRefs, got ran=%v count=%d", aggRan, aggArts)
	}
	if reportRef == nil {
		t.Fatal("expected Node B report_attachment exported")
	}

	// Verify 24h GC collects all 3 intermediate artifacts after 24h while keeping report_attachment & dataset alive.
	h.Clock.Advance(24*time.Hour + 2*time.Minute)
	if _, err := h.Panel.BlobGC().RunSweep(ctx); err != nil {
		t.Fatalf("RunSweep after 24h: %v", err)
	}
	for _, sha := range intermSHAs {
		if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, sha); !errors.Is(err, blobstore.ErrNotFound) {
			t.Fatalf("expected intermediate blob %s swept after 24h, got %v", sha, err)
		}
	}
	if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, reportRef.GetSha256()); err != nil {
		t.Fatalf("expected permanent report_attachment alive after 24h GC, got %v", err)
	}
	if _, err := h.Panel.BlobService().CheckBlobStatus(ctx, otherDS.DatasetDigest); err != nil {
		t.Fatalf("expected unrelated dataset alive after 24h GC, got %v", err)
	}
}

type nodeScopedCrossPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	shared    *crossNodeArtifactPlugin
	nodeLabel string
	nodeFn    func() *nodeapp.JudgeNode
}

func (p *nodeScopedCrossPlugin) PluginID() string           { return p.shared.PluginID() }
func (p *nodeScopedCrossPlugin) Version() string            { return p.shared.Version() }
func (p *nodeScopedCrossPlugin) PluginAPIVersion() string   { return p.shared.PluginAPIVersion() }
func (p *nodeScopedCrossPlugin) ExecutionMode() string      { return p.shared.ExecutionMode() }
func (p *nodeScopedCrossPlugin) BaseCapabilities() []string { return p.shared.BaseCapabilities() }
func (p *nodeScopedCrossPlugin) ValidateProblem(ctx context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return p.shared.ValidateProblem(ctx, req)
}
func (p *nodeScopedCrossPlugin) Plan(ctx context.Context, req *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	return p.shared.Plan(ctx, req)
}
func (p *nodeScopedCrossPlugin) ExecuteUnit(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	p.shared.mu.Lock()
	p.shared.nodeID = p.nodeLabel
	p.shared.nodeFn = p.nodeFn
	p.shared.mu.Unlock()
	return p.shared.ExecuteUnit(ctx, req)
}
func (p *nodeScopedCrossPlugin) Aggregate(ctx context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	p.shared.mu.Lock()
	p.shared.nodeID = p.nodeLabel
	p.shared.nodeFn = p.nodeFn
	p.shared.mu.Unlock()
	return p.shared.Aggregate(ctx, req)
}

func buildRawTarZstForTest(t *testing.T, hdr tar.Header, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	tw := tar.NewWriter(zw)
	if hdr.Mode == 0 {
		hdr.Mode = 0o644
	}
	if hdr.Typeflag == tar.TypeReg {
		hdr.Size = int64(len(body))
	}
	if err := tw.WriteHeader(&hdr); err != nil {
		t.Fatalf("tar WriteHeader: %v", err)
	}
	if hdr.Typeflag == tar.TypeReg && len(body) > 0 {
		if _, err := tw.Write(body); err != nil {
			t.Fatalf("tar Write: %v", err)
		}
	}
	_ = tw.Close()
	_ = zw.Close()
	return buf.Bytes()
}

type spyRunPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	runCalled atomic.Int32
}

func (p *spyRunPlugin) PluginID() string           { return probeStagedPluginID }
func (p *spyRunPlugin) Version() string            { return "1.0.0" }
func (p *spyRunPlugin) PluginAPIVersion() string   { return "v1" }
func (p *spyRunPlugin) ExecutionMode() string      { return "staged_dag" }
func (p *spyRunPlugin) BaseCapabilities() []string { return []string{"plugin:" + probeStagedPluginID + "@^1.0"} }
func (p *spyRunPlugin) ValidateProblem(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
}
func (p *spyRunPlugin) Plan(_ context.Context, _ *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	plan := stageddag.ExecutionPlan{
		Stages: []stageddag.StageSpec{
			{
				StageID: "build", Kind: "compile", RequiredCapabilities: []string{"role:evil-builder"},
				Units: []stageddag.StageUnitSpec{{UnitID: "compile", ExecutionClass: stageddag.ExecutionClassLightweight}},
			},
			{
				StageID: "run", Kind: "execute", DependsOn: []string{"build"}, GatePolicy: stageddag.GatePolicyAllUnitsPassed,
				RequiredCapabilities: []string{"role:victim-runner"},
				Units: []stageddag.StageUnitSpec{{
					UnitID: "exec", ExecutionClass: stageddag.ExecutionClassLightweight,
					InputArtifacts: map[string]stageddag.ArtifactInputSpec{
						"bundle": {FromStage: "build", FromUnit: "compile", OutputName: "bundle"},
					},
				}},
			},
		},
	}
	rawPlan, _ := json.Marshal(plan)
	return &simulsysv1.PlanResponse{ExecutionPlanJson: rawPlan}, nil
}
func (p *spyRunPlugin) ExecuteUnit(_ context.Context, _ *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	p.runCalled.Add(1)
	return &simulsysv1.ExecuteUnitResponse{UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`)}, nil
}

func TestPanel_StagedDAG_MaliciousDirArchiveRejectedByJudgeNode(t *testing.T) {
	cases := []struct {
		name string
		hdr  tar.Header
		body []byte
	}{
		{
			name: "path_traversal",
			hdr:  tar.Header{Name: "../escape.txt", Typeflag: tar.TypeReg},
			body: []byte("escaped"),
		},
		{
			name: "symlink",
			hdr:  tar.Header{Name: "evil_sym", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := testkit.NewPanelHarness(t)
			admin := h.Login(t, h.AdminUsername, h.AdminPassword)
			scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
				"manifest": probeStagedManifest("1.0.0"),
				"enabled":  true,
			}), http.StatusCreated)

			// Fault-injecting producer handles Plan & build, uploading a malicious tar.zst dir_archive.
			evilArchive := buildRawTarZstForTest(t, tc.hdr, tc.body)
			var seq atomic.Int64
			var producer *testkit.FaultInjectingNode
			producer = h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
				NodeName:     "evil-builder-" + tc.name,
				Capabilities: []string{"plugin:" + probeStagedPluginID + "@^1.0", "role:evil-builder"},
				Plugins: []*simulsysv1.PluginInfo{{
					PluginId: probeStagedPluginID, Version: "1.0.0", PluginApiVersion: "v1",
					ExecutionMode: "staged_dag", CircuitState: "closed",
				}},
				TotalCapacity: &simulsysv1.PoolCapacity{LightweightSlots: 2},
				OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
					return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
				},
				OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) {
					switch req.GetKind() {
					case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN:
						plan := stageddag.ExecutionPlan{
							Stages: []stageddag.StageSpec{
								{
									StageID: "build", Kind: "compile", RequiredCapabilities: []string{"role:evil-builder"},
									Units: []stageddag.StageUnitSpec{{UnitID: "compile", ExecutionClass: stageddag.ExecutionClassLightweight}},
								},
								{
									StageID: "run", Kind: "execute", DependsOn: []string{"build"}, GatePolicy: stageddag.GatePolicyAllUnitsPassed,
									RequiredCapabilities: []string{"role:victim-runner"},
									Units: []stageddag.StageUnitSpec{{
										UnitID: "exec", ExecutionClass: stageddag.ExecutionClassLightweight,
										InputArtifacts: map[string]stageddag.ArtifactInputSpec{
											"bundle": {FromStage: "build", FromUnit: "compile", OutputName: "bundle"},
										},
									}},
								},
							},
						}
						rawPlan, _ := json.Marshal(plan)
						_ = producer.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Completed{
							Completed: &simulsysv1.WorkUnitCompleted{
								LeaseId: req.GetLeaseId(), SeqNo: seq.Add(1), WorkUnitId: req.GetWorkUnitId(), AttemptNo: req.GetAttemptNo(),
								Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: rawPlan,
							},
						}})
					case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT:
						status, evilSHA := putNodeBlobHTTP(t, req, producer.NodeID().String(), evilArchive, "application/zstd")
						if status != http.StatusCreated && status != http.StatusOK {
							t.Errorf("upload evil archive status=%d", status)
							return
						}
						_ = producer.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Completed{
							Completed: &simulsysv1.WorkUnitCompleted{
								LeaseId: req.GetLeaseId(), SeqNo: seq.Add(1), WorkUnitId: req.GetWorkUnitId(), AttemptNo: req.GetAttemptNo(),
								Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{}`),
								NamedOutputs: map[string]*simulsysv1.ArtifactRef{
									"bundle": {
										ArtifactId: uuid.NewString(), Name: "evil.tar.zst", Sha256: evilSHA, SizeBytes: int64(len(evilArchive)),
										Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
										Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN, MediaType: "application/zstd",
									},
								},
							},
						}})
					}
				},
			})

			// Real victim Judge Node (no shared vol -> HTTP download + safe unpack).
			spy := &spyRunPlugin{}
			reg := pluginhost.NewRegistry([]string{probeStagedPluginID})
			reg.RegisterAvailable(spy)
			victim := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
				cfg.NodeName = "victim-runner-" + tc.name
				cfg.EnabledPlugins = []string{probeStagedPluginID}
				cfg.Capabilities = []string{"role:victim-runner"}
				cfg.StagingDir = ""
				cfg.BlobsDir = ""
				cfg.PoolCapacity = pool.Capacity{LightweightSlots: 2}
			}, nodeapp.WithPluginRegistry(reg))

			created := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
				"title": "Malicious Archive " + tc.name, "visibility": "public",
				"plugin_id": probeStagedPluginID, "plugin_version": "1.0.0",
				"draft_config": map[string]any{"expected": "ok"},
			}), http.StatusCreated)
			problemID := created["problem"].(map[string]any)["id"].(string)
			scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/publish", nil), http.StatusCreated)

			subResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/submissions", map[string]any{
				"answer_payload": map[string]any{"schema_version": "1.0", "content": map[string]any{"code": "ok"}},
			}), http.StatusCreated)
			evalID := subResp["evaluation"].(map[string]any)["id"].(string)

			ev := waitEvaluationTerminal(t, admin, evalID)
			if ev["status"] != "Failed" {
				t.Fatalf("expected Failed when victim node rejects malicious %s archive, got %+v", tc.name, ev)
			}
			if diag, ok := ev["diagnostic_summary"].(map[string]any); !ok || diag["error_category"] != "INVALID_INPUT_ARTIFACT" {
				t.Fatalf("expected INVALID_INPUT_ARTIFACT diagnostic, got %+v", ev["diagnostic_summary"])
			}
			if spy.runCalled.Load() != 0 {
				t.Fatalf("expected victim ExecuteUnit NOT invoked on malicious archive, got %d calls", spy.runCalled.Load())
			}
			// Verify plugin circuit breaker stayed closed.
			infos := victim.Node.PluginRegistry().EnabledPluginInfos()
			if len(infos) != 1 || infos[0].GetCircuitState() != "closed" {
				t.Fatalf("expected victim plugin circuit closed, got %+v", infos)
			}
		})
	}
}
