package app_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	v1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/testkit"
)

func TestSubjectiveReview_DispatchAttachmentScopeAndRunningCancel(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	work := make(chan *v1.DispatchWorkUnit, 1)
	cancels := make(chan *v1.CancelWorkUnit, 1)
	node := e.h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		Capabilities:  []string{"plugin:builtin.subjective@^1.0"},
		Plugins:       []*v1.PluginInfo{{PluginId: "builtin.subjective", Version: "1.0.0", PluginApiVersion: "v1", ExecutionMode: "single_shot", CircuitState: "closed"}},
		TotalCapacity: &v1.PoolCapacity{LightweightSlots: 1},
		OnValidateProblem: func(_ context.Context, req *v1.DispatchValidateProblem) (*v1.ValidateProblemResponse, bool) {
			return &v1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *v1.DispatchWorkUnit) { work <- req },
		OnCancelWork:   func(req *v1.CancelWorkUnit) { cancels <- req },
	})
	p := createSubjectiveProblem(t, e, subjectiveConfig)
	e.publish(t, e.inst2, p)
	aid := e.createAssessment(t, e.inst1, nil)
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 30, nil)
	startAssessment(t, e.stuA, path)
	asset := uploadSubjectiveAttachment(t, e, e.stuA, strings.Replace(item, "/api/", "/data/", 1)+"/uploads/attachments", "dispatched attachment")
	unlisted := uploadSubjectiveAttachment(t, e, e.stuA, "/data/v1/uploads/attachments", "undispatched attachment")
	sub := submitSubjective(t, e.stuA, item, "two words", asset)
	var dispatch *v1.DispatchWorkUnit
	select {
	case dispatch = <-work:
	case <-time.After(3 * time.Second):
		t.Fatal("Judge Node did not receive work")
	}
	read := func(nodeID, token string, att map[string]any) *http.Response {
		return doRawDataReq(t, http.MethodGet, dispatch.GetDataBaseUrl()+"/data/v1/nodes/"+nodeID+"/blobs/"+att["sha256"].(string), nil, map[string]string{
			"Authorization": "Bearer " + token, "Range": "bytes=0-9",
		}, nil)
	}
	token := dispatch.GetDataAccessToken()
	response := read(node.NodeID().String(), token, asset)
	payload, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusPartialContent || string(payload) != "dispatched" {
		t.Fatalf("scoped attachment range: %d %q %v", response.StatusCode, payload, err)
	}
	responseJSON(t, read(node.NodeID().String(), token, unlisted), http.StatusForbidden, nil)
	responseJSON(t, read(e.ids["stua"], token, asset), http.StatusForbidden, nil)
	responseJSON(t, read(node.NodeID().String(), node.NodeCredential(), asset), http.StatusUnauthorized, nil)
	queued := submitSubjective(t, e.stuA, item, "also valid")
	queuedEval := "/api/v1/evaluations/" + queued.Evaluation.ID.String()
	if view := getAssessmentEvaluation(t, e.inst1.DoJSON(t, http.MethodGet, queuedEval, nil)); view.Status != "Pending" {
		t.Fatalf("expected Pending while the only slot is occupied, got %s", view.Status)
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, queuedEval+"/cancel", nil), http.StatusOK, nil)
	waitForEvaluationStatus(t, e.inst1, queued, "Canceled")
	cancel := "/api/v1/evaluations/" + sub.Evaluation.ID.String() + "/cancel"
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, cancel, nil), http.StatusOK, nil)
	select {
	case req := <-cancels:
		if req.GetLeaseId() != dispatch.GetLeaseId() {
			t.Fatalf("wrong lease canceled: %v", req)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("manager cancellation did not reach the occupied Judge Node")
	}
	waitForEvaluationStatus(t, e.inst1, sub, "Canceled")
}
