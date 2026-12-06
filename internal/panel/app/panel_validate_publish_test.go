package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/panel/app"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

func TestPanel_ValidateProblem_PublishRevision_ScopedDataToken_StudentVisibleProjection_ArchiveAndDeleteProtection(t *testing.T) {
	var referencedRevID atomic.Value
	refChecker := service.RevisionReferenceCheckerFunc(func(_ context.Context, _ pgx.Tx, revID uuid.UUID) (bool, error) {
		if v := referencedRevID.Load(); v != nil && v.(uuid.UUID) == revID {
			return true, nil
		}
		return false, nil
	})

	h := testkit.NewPanelHarness(t, testkit.WithPanelOptions(app.WithRevisionReferenceChecker(refChecker)))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "inst_pub", "email": "inst_pub@simulsys.local", "display_name": "Inst Pub", "password": "InstPass123!", "global_role": "instructor"},
			{"username": "stu_pub", "email": "stu_pub@simulsys.local", "display_name": "Stu Pub", "password": "StuPass123!", "global_role": "student"},
		},
	})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import users failed: %d", imp.StatusCode)
	}
	inst := h.Login(t, "inst_pub", "InstPass123!")
	student := h.Login(t, "stu_pub", "StuPass123!")

	// Register builtin.objective manifest on Panel.
	r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("register plugin failed: %d", r.StatusCode)
	}

	// Create Problem A (public) with Dataset A and Problem B with Dataset B.
	createProb := func(title, vis, answer string) string {
		resp := inst.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
			"title":          title,
			"statement_md":   "# " + title,
			"visibility":     vis,
			"plugin_id":      "builtin.objective",
			"plugin_version": "1.0.0",
			"draft_config":   validObjectiveDraftConfig(answer),
		})
		var out struct {
			Problem struct {
				ID string `json:"id"`
			} `json:"problem"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("create problem %q failed: %d", title, resp.StatusCode)
		}
		return out.Problem.ID
	}
	uploadDS := func(probID string, files map[string]string) string {
		resp := doRawDataReq(t, http.MethodPost, h.BaseURL()+"/api/v1/problems/"+probID+"/dataset", buildTestTar(t, files), map[string]string{
			httpapi.CSRFHeaderName: inst.CSRFToken,
			"Content-Type":         "application/x-tar",
		}, []*http.Cookie{inst.SessionCookie, inst.CSRFCookie})
		var out struct {
			DatasetDigest string `json:"dataset_digest"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload dataset for %s failed: %d", probID, resp.StatusCode)
		}
		return out.DatasetDigest
	}

	probA := createProb("Public Objective Quiz", "public", "4")
	probB := createProb("Other Secret Problem", "private", "5")
	digestA := uploadDS(probA, map[string]string{"a.txt": "dataset-A-content"})
	digestB := uploadDS(probB, map[string]string{"b.txt": "dataset-B-secret"})

	// Connect FaultInjectingNode over real NodeControlService gRPC; inside ValidateProblem verify scoped sim_data_* token!
	var tokenCheckErr error
	var tokenCheckMu sync.Mutex
	var validationToken string
	h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:     "validator-node",
		Capabilities: []string{"plugin:builtin.objective@^1.0"},
		Plugins: []*simulsysv1.PluginInfo{
			{
				PluginId:         "builtin.objective",
				Version:          "1.0.0",
				PluginApiVersion: "v1",
				ExecutionMode:    "single_shot",
				CircuitState:     "closed",
			},
		},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			tokenCheckMu.Lock()
			defer tokenCheckMu.Unlock()
			validationToken = req.GetDataAccessToken()
			if req.GetValidationRequestId() == "" || req.GetDeadlineMs() <= 0 {
				tokenCheckErr = context.DeadlineExceeded
			}
			// Scoped sim_data_* token MUST allow target datasetA manifest...
			okResp := doRawDataReq(t, http.MethodGet, req.GetDataBaseUrl()+"/data/v1/datasets/"+digestA+"/manifest", nil, map[string]string{
				"Authorization": "Bearer " + req.GetDataAccessToken(),
			}, nil)
			okResp.Body.Close()
			if okResp.StatusCode != http.StatusOK {
				t.Errorf("scoped ValidateProblem token failed on target datasetA: status=%d", okResp.StatusCode)
			}
			// ...and MUST strictly DENY cross-problem datasetB!
			denyResp := doRawDataReq(t, http.MethodGet, req.GetDataBaseUrl()+"/data/v1/datasets/"+digestB+"/manifest", nil, map[string]string{
				"Authorization": "Bearer " + req.GetDataAccessToken(),
			}, nil)
			denyResp.Body.Close()
			if denyResp.StatusCode != http.StatusForbidden {
				t.Errorf("scoped ValidateProblem token MUST be denied 403 on cross-problem datasetB, got %d", denyResp.StatusCode)
			}
			return &simulsysv1.ValidateProblemResponse{
				ValidationRequestId: req.GetValidationRequestId(),
				Valid:               true,
				DerivedSummaryJson:  []byte(`{"item_count":1}`),
			}, true
		},
	})

	// 1. Publish Revision #1 of Problem A.
	pub1 := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probA+"/publish", map[string]any{
		"default_scoring": map[string]any{"max_points": 100},
	})
	var pub1Body struct {
		ValidationRequestID string `json:"validation_request_id"`
		Revision            struct {
			ID            string         `json:"id"`
			RevisionNo    int            `json:"revision_no"`
			DatasetDigest string         `json:"dataset_digest"`
			ProblemConfig map[string]any `json:"problem_config"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(pub1.Body).Decode(&pub1Body)
	pub1.Body.Close()
	if pub1.StatusCode != http.StatusCreated || pub1Body.Revision.RevisionNo != 1 || pub1Body.Revision.DatasetDigest != digestA || pub1Body.ValidationRequestID == "" {
		t.Fatalf("unexpected publish #1 response: status=%d body=%+v", pub1.StatusCode, pub1Body)
	}
	tokenCheckMu.Lock()
	token, checkErr := validationToken, tokenCheckErr
	tokenCheckMu.Unlock()
	if checkErr != nil {
		t.Fatalf("token check failed: %v", checkErr)
	}
	stale := doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+digestA+"/manifest", nil,
		map[string]string{"Authorization": "Bearer " + token}, nil)
	stale.Body.Close()
	if stale.StatusCode != http.StatusForbidden {
		t.Fatalf("completed validation token still grants dataset access: %d", stale.StatusCode)
	}
	rev1ID := uuid.MustParse(pub1Body.Revision.ID)

	// Verify dataset was permanently pinned (owner_type='dataset_manifest', expires_at IS NULL) for rev1!
	var permCount int
	if err := h.DB.Pool.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM blob_references
		WHERE owner_type = $1 AND owner_id = $2 AND expires_at IS NULL`,
		store.BlobOwnerDatasetManifest, rev1ID.String()).Scan(&permCount); err != nil || permCount < 2 {
		t.Fatalf("expected permanent dataset_manifest blob_references for published revision, count=%d err=%v", permCount, err)
	}

	// 2. Edit draft (answer_key -> "5") and Publish Revision #2 -> monotonic revision_no == 2, rev1 remains immutable!
	editResp := inst.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+probA, map[string]any{
		"draft_config": validObjectiveDraftConfig("5"),
	})
	editResp.Body.Close()
	if editResp.StatusCode != http.StatusOK {
		t.Fatalf("edit draft failed: %d", editResp.StatusCode)
	}

	pub2 := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probA+"/publish", nil)
	var pub2Body struct {
		Revision struct {
			ID         string `json:"id"`
			RevisionNo int    `json:"revision_no"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(pub2.Body).Decode(&pub2Body)
	pub2.Body.Close()
	if pub2.StatusCode != http.StatusCreated || pub2Body.Revision.RevisionNo != 2 {
		t.Fatalf("expected publish #2 revision_no=2, got status=%d body=%+v", pub2.StatusCode, pub2Body)
	}
	rev2ID := uuid.MustParse(pub2Body.Revision.ID)

	// Confirm rev1 still holds frozen answer_key="4" for Problem Maintainer.
	r1Author := inst.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probA+"/revisions/"+rev1ID.String(), nil)
	var r1AuthorBody struct {
		Revision struct {
			ProblemConfig struct {
				Items []map[string]any `json:"items"`
			} `json:"problem_config"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(r1Author.Body).Decode(&r1AuthorBody)
	r1Author.Body.Close()
	if r1Author.StatusCode != http.StatusOK || r1AuthorBody.Revision.ProblemConfig.Items[0]["answer_key"] != "4" {
		t.Fatalf("expected rev1 immutable answer_key='4' in authoring view, got %d %+v", r1Author.StatusCode, r1AuthorBody)
	}

	// 3. Recursive default-deny x-student-visible projection on Student reading public Problem & Revisions!
	stuProb := student.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probA, nil)
	var stuProbBody map[string]any
	_ = json.NewDecoder(stuProb.Body).Decode(&stuProbBody)
	stuProb.Body.Close()
	if stuProb.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for student reading public problem, got %d", stuProb.StatusCode)
	}
	probObj := stuProbBody["problem"].(map[string]any)
	if _, leaked := probObj["draft_config"]; leaked {
		t.Fatalf("student view MUST NOT contain draft_config: %+v", probObj)
	}
	if _, leaked := probObj["draft_dataset_digest"]; leaked {
		t.Fatalf("student view MUST NOT contain draft_dataset_digest: %+v", probObj)
	}
	latestRev := probObj["latest_revision"].(map[string]any)
	if _, leaked := latestRev["problem_config"]; leaked {
		t.Fatalf("student revision view MUST NOT contain full problem_config: %+v", latestRev)
	}
	pubCfg := latestRev["public_problem_config"].(map[string]any)
	items := pubCfg["items"].([]any)
	item0 := items[0].(map[string]any)
	if item0["item_id"] != "q1" || item0["prompt"] != "2 + 2 = ?" {
		t.Fatalf("expected visible fields in public_problem_config, got %+v", item0)
	}
	if _, leaked := item0["answer_key"]; leaked {
		t.Fatalf("SECURITY VIOLATION: items[0].answer_key leaked to student in public_problem_config: %+v", item0)
	}

	// Also verify student GET /api/v1/problems/{id}/revisions/{rev2ID} strips items[].answer_key.
	stuRev := student.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probA+"/revisions/"+rev2ID.String(), nil)
	var stuRevBody map[string]any
	_ = json.NewDecoder(stuRev.Body).Decode(&stuRevBody)
	stuRev.Body.Close()
	if stuRev.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for student reading public revision, got %d", stuRev.StatusCode)
	}
	revItem0 := stuRevBody["revision"].(map[string]any)["public_problem_config"].(map[string]any)["items"].([]any)[0].(map[string]any)
	if _, leaked := revItem0["answer_key"]; leaked {
		t.Fatalf("SECURITY VIOLATION: items[0].answer_key leaked on GET revision: %+v", revItem0)
	}

	// 4. Archive Revision #1 -> Audit Log recorded & student cannot read archived revision.
	archResp := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probA+"/revisions/"+rev1ID.String()+"/archive", nil)
	archResp.Body.Close()
	if archResp.StatusCode != http.StatusOK {
		t.Fatalf("archive rev1 failed: %d", archResp.StatusCode)
	}
	stuArch := student.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probA+"/revisions/"+rev1ID.String(), nil)
	stuArch.Body.Close()
	if stuArch.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for student reading archived revision, got %d", stuArch.StatusCode)
	}

	// 5. Hard-delete protection via RevisionReferenceChecker seam:
	//    - rev2 is marked referenced -> 409 REVISION_IN_USE!
	//    - rev1 is unreferenced -> 200 OK!
	referencedRevID.Store(rev2ID)
	delRef := inst.DoJSON(t, http.MethodDelete, "/api/v1/problems/"+probA+"/revisions/"+rev2ID.String(), nil)
	delCode := decodeErrCode(t, delRef)
	delRef.Body.Close()
	if delRef.StatusCode != http.StatusConflict || delCode != httpapi.CodeRevisionInUse {
		t.Fatalf("expected 409 REVISION_IN_USE deleting referenced revision, got %d %s", delRef.StatusCode, delCode)
	}

	delUnref := inst.DoJSON(t, http.MethodDelete, "/api/v1/problems/"+probA+"/revisions/"+rev1ID.String(), nil)
	delUnref.Body.Close()
	if delUnref.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deleting unreferenced revision, got %d", delUnref.StatusCode)
	}

	// 6. Verify Audit Log entries for revision_published and revision_archived.
	for _, action := range []string{"problem.revision_published", "problem.revision_archived"} {
		ar := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action="+action, nil)
		var ab struct {
			AuditLogs []map[string]any `json:"audit_logs"`
		}
		_ = json.NewDecoder(ar.Body).Decode(&ab)
		ar.Body.Close()
		if ar.StatusCode != http.StatusOK || len(ab.AuditLogs) == 0 {
			t.Fatalf("expected audit log entry for %q, got %d len=%d", action, ar.StatusCode, len(ab.AuditLogs))
		}
	}
}

func TestPanel_ValidateProblem_TimeoutLateResponse_Disconnect_AndConcurrentDraftEdit(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("register plugin failed: %d", r.StatusCode)
	}

	createResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Publish validation fault target",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config":   validObjectiveDraftConfig("4"),
	})
	var created struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(createResp.Body).Decode(&created)
	createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create problem failed: %d", createResp.StatusCode)
	}
	probID := created.Problem.ID

	countRevisions := func() int {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+"/revisions", nil)
		defer resp.Body.Close()
		var out struct {
			Revisions []map[string]any `json:"revisions"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return len(out.Revisions)
	}

	// Start FaultInjectingNode over real NodeControlService gRPC.
	fn := h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:     "validation-fault-node",
		Capabilities: []string{"plugin:builtin.objective@^1.0"},
		Plugins: []*simulsysv1.PluginInfo{
			{
				PluginId:         "builtin.objective",
				Version:          "1.0.0",
				PluginApiVersion: "v1",
				ExecutionMode:    "single_shot",
				CircuitState:     "closed",
			},
		},
	})

	// Scenario A: Plugin returns PROBLEM_CONFIG_INVALID with structured diagnostics -> 400 PROBLEM_CONFIG_INVALID, 0 revisions.
	fn.SetValidateHandler(func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
		return &simulsysv1.ValidateProblemResponse{
			ValidationRequestId: req.GetValidationRequestId(),
			Valid:               false,
			Diagnostics: []*simulsysv1.ValidationDiagnostic{
				{Path: "/items/0/answer_key", Code: "INVALID_OPTION", Message: "answer_key not in options", Severity: "error"},
			},
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  "invalid answer_key",
			},
		}, true
	})
	respA := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	var envA httpapi.ErrorEnvelope
	_ = json.NewDecoder(respA.Body).Decode(&envA)
	respA.Body.Close()
	if respA.StatusCode != http.StatusBadRequest || envA.Error.Code != httpapi.CodeProblemConfigInvalid {
		t.Fatalf("Scenario A expected 400 PROBLEM_CONFIG_INVALID, got %d %+v", respA.StatusCode, envA)
	}
	if countRevisions() != 0 {
		t.Fatalf("Scenario A MUST NOT publish a revision")
	}

	// Scenario B: Plugin returns TRANSIENT_INFRA_ERROR -> 503 TRANSIENT_INFRA_ERROR, 0 revisions.
	fn.SetValidateHandler(func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
		return &simulsysv1.ValidateProblemResponse{
			ValidationRequestId: req.GetValidationRequestId(),
			Valid:               false,
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
				Category: "SANDBOX_INTERNAL",
				Message:  "temporary storage glitch",
			},
		}, true
	})
	respB := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	codeB := decodeErrCode(t, respB)
	respB.Body.Close()
	if respB.StatusCode != http.StatusServiceUnavailable || codeB != httpapi.CodeTransientInfraError {
		t.Fatalf("Scenario B expected 503 TRANSIENT_INFRA_ERROR, got %d %s", respB.StatusCode, codeB)
	}
	if countRevisions() != 0 {
		t.Fatalf("Scenario B MUST NOT publish a revision")
	}

	// Scenario C: Timeout past deadline_ms + late Valid=true response MUST NEVER publish a revision!
	fn.SetValidateHandler(func(_ context.Context, _ *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
		return nil, false // withhold response past deadline
	})
	type httpResult struct {
		status int
		code   string
	}
	resCh := make(chan httpResult, 1)
	go func() {
		r := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", map[string]any{"deadline_ms": 2000})
		c := decodeErrCode(t, r)
		r.Body.Close()
		resCh <- httpResult{status: r.StatusCode, code: c}
	}()

	lateReq := fn.WaitValidateRequest(t, 5*time.Second)
	// Advance FakeClock past deadline_ms (2000ms) -> Panel times out immediately!
	h.Clock.Advance(3 * time.Second)
	resC := <-resCh
	if resC.status != http.StatusServiceUnavailable || resC.code != httpapi.CodeTransientInfraError {
		t.Fatalf("Scenario C expected 503 TRANSIENT_INFRA_ERROR on deadline expiry, got %+v", resC)
	}

	// Now send a LATE ValidateProblemResponse(Valid=true) with the expired validation_request_id!
	_ = fn.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
			ValidateResp: &simulsysv1.ValidateProblemResponse{
				ValidationRequestId: lateReq.GetValidationRequestId(),
				Valid:               true,
			},
		},
	})
	time.Sleep(100 * time.Millisecond)
	if countRevisions() != 0 {
		t.Fatalf("Scenario C INVARIANT VIOLATION: late ValidateProblemResponse after deadline published a revision!")
	}

	// Scenario D: Node stream disconnects mid-flight -> Panel immediately returns 503 TRANSIENT_INFRA_ERROR!
	resChD := make(chan httpResult, 1)
	go func() {
		r := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", map[string]any{"deadline_ms": 30000})
		c := decodeErrCode(t, r)
		r.Body.Close()
		resChD <- httpResult{status: r.StatusCode, code: c}
	}()
	_ = fn.WaitValidateRequest(t, 5*time.Second)
	fn.DropStream()
	select {
	case resD := <-resChD:
		if resD.status != http.StatusServiceUnavailable || resD.code != httpapi.CodeTransientInfraError {
			t.Fatalf("Scenario D expected 503 TRANSIENT_INFRA_ERROR on node disconnect, got %+v", resD)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Scenario D timed out waiting for Panel to fail ValidateProblem after node disconnect")
	}
	if countRevisions() != 0 {
		t.Fatalf("Scenario D MUST NOT publish a revision")
	}

	// Scenario E: Concurrent draft edit during in-flight ValidateProblem -> optimistic lock rejects ("no validate A, publish B")!
	fn.Reconnect(t, nil)
	releaseValidation := make(chan struct{})
	fn.SetValidateHandler(func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
		<-releaseValidation
		return &simulsysv1.ValidateProblemResponse{
			ValidationRequestId: req.GetValidationRequestId(),
			Valid:               true,
		}, true
	})

	resChE := make(chan httpResult, 1)
	go func() {
		r := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
		c := decodeErrCode(t, r)
		r.Body.Close()
		resChE <- httpResult{status: r.StatusCode, code: c}
	}()

	// Wait until ValidateProblem for Draft A (answer_key="4") is in flight on the node...
	_ = fn.WaitValidateRequest(t, 5*time.Second)

	// Concurrently mutate Problem draft to Draft B (answer_key="5") -> increments draft_version!
	patchResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+probID, map[string]any{
		"draft_config": validObjectiveDraftConfig("5"),
	})
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("concurrent draft PATCH failed: %d", patchResp.StatusCode)
	}

	// Now allow Draft A's validation to return Valid=true -> optimistic lock MUST reject 409 DRAFT_VERSION_CONFLICT!
	close(releaseValidation)
	resE := <-resChE
	if resE.status != http.StatusConflict || resE.code != httpapi.CodeDraftVersionConflict {
		t.Fatalf("Scenario E expected 409 DRAFT_VERSION_CONFLICT on concurrent edit, got %+v", resE)
	}
	if countRevisions() != 0 {
		t.Fatalf("Scenario E INVARIANT VIOLATION: published revision despite concurrent draft edit!")
	}

	// Re-validating Draft B cleanly publishes Revision #1 with answer_key="5"!
	fn.SetValidateHandler(func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
		return &simulsysv1.ValidateProblemResponse{
			ValidationRequestId: req.GetValidationRequestId(),
			Valid:               true,
		}, true
	})
	okPub := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	var okBody struct {
		Revision struct {
			RevisionNo    int `json:"revision_no"`
			ProblemConfig struct {
				Items []map[string]any `json:"items"`
			} `json:"problem_config"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(okPub.Body).Decode(&okBody)
	okPub.Body.Close()
	if okPub.StatusCode != http.StatusCreated || okBody.Revision.RevisionNo != 1 || okBody.Revision.ProblemConfig.Items[0]["answer_key"] != "5" {
		t.Fatalf("expected clean publish of Draft B (answer_key='5'), got %d %+v", okPub.StatusCode, okBody)
	}

	// Revocation must also fail a pending validation request immediately, without advancing its deadline.
	fn.SetValidateHandler(func(context.Context, *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
		return nil, false
	})
	revokedResult := make(chan httpResult, 1)
	go func() {
		r := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", map[string]any{"deadline_ms": 30000})
		defer r.Body.Close()
		revokedResult <- httpResult{status: r.StatusCode, code: decodeErrCode(t, r)}
	}()
	fn.WaitValidateRequest(t, 5*time.Second)
	revoke := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/"+fn.NodeID().String()+"/revoke", nil)
	revoke.Body.Close()
	if revoke.StatusCode != http.StatusOK {
		t.Fatalf("revoke node: %d", revoke.StatusCode)
	}
	select {
	case result := <-revokedResult:
		if result.status != http.StatusServiceUnavailable || result.code != httpapi.CodeTransientInfraError || countRevisions() != 1 {
			t.Fatalf("pending validation after revocation: %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending validation did not fail on revocation")
	}
}

type controllablePlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	mu      sync.Mutex
	handler func(ctx context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error)
}

func (p *controllablePlugin) PluginID() string           { return "builtin.objective" }
func (p *controllablePlugin) Version() string            { return "1.0.0" }
func (p *controllablePlugin) PluginAPIVersion() string   { return "v1" }
func (p *controllablePlugin) ExecutionMode() string      { return "single_shot" }
func (p *controllablePlugin) BaseCapabilities() []string { return []string{"plugin:builtin.objective@^1.0"} }
func (p *controllablePlugin) SetHandler(fn func(ctx context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error)) {
	p.mu.Lock()
	p.handler = fn
	p.mu.Unlock()
}
func (p *controllablePlugin) ValidateProblem(ctx context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	p.mu.Lock()
	fn := p.handler
	p.mu.Unlock()
	return fn(ctx, req)
}

func TestJudgeNode_PluginHost_ValidateProblem_CreditReturn_ContextCancel_CrashCircuit_AndConfigDefectNoCircuit(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("register plugin failed: %d", r.StatusCode)
	}

	createResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Real Node PluginHost validation",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config":   validObjectiveDraftConfig("4"),
	})
	var created struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(createResp.Body).Decode(&created)
	createResp.Body.Close()
	probID := created.Problem.ID

	plug := &controllablePlugin{}
	reg := pluginhost.NewRegistry(nil)
	reg.RegisterAvailable(plug)

	// Start a REAL Judge Node with exactly 1 lightweight slot so any leaked credit immediately blocks future calls!
	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "real-validation-node"
		cfg.EnabledPlugins = []string{"builtin.objective"}
		cfg.PoolCapacity = pool.Capacity{LightweightSlots: 1}
	}, nodeapp.WithPluginRegistry(reg))

	// 1. 4 consecutive PROBLEM_CONFIG_INVALID responses MUST NEVER trip the circuit breaker (threshold=3) and MUST return lightweight Credit!
	plug.SetHandler(func(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
		return &simulsysv1.PluginValidateProblemResponse{
			Valid: false,
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  "bad config",
			},
		}, nil
	})
	for i := 0; i < 4; i++ {
		pr := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
		code := decodeErrCode(t, pr)
		pr.Body.Close()
		if pr.StatusCode != http.StatusBadRequest || code != httpapi.CodeProblemConfigInvalid {
			t.Fatalf("attempt %d expected 400 PROBLEM_CONFIG_INVALID, got %d %s", i, pr.StatusCode, code)
		}
	}
	if state, errs := reg.CircuitStats("builtin.objective", "1.0.0"); state != "closed" || errs != 0 {
		t.Fatalf("PROBLEM_CONFIG_INVALID MUST NOT count toward circuit breaker: got state=%q errs=%d", state, errs)
	}
	waitEventually(t, 3*time.Second, func() bool {
		return nh.Node.Pool().AvailableCredits().GetLightweightSlots() == 1
	})

	// 2. Plugin exceeds deadline_ms -> Judge Node cancels plugin Context immediately, releases lightweight Credit, records infra failure!
	ctxCanceled := make(chan struct{}, 1)
	pluginEntered := make(chan struct{}, 1)
	plug.SetHandler(func(ctx context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
		pluginEntered <- struct{}{}
		<-ctx.Done()
		ctxCanceled <- struct{}{}
		return nil, ctx.Err()
	})
	timeoutResCh := make(chan int, 1)
	go func() {
		pr := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", map[string]any{"deadline_ms": 1500})
		pr.Body.Close()
		timeoutResCh <- pr.StatusCode
	}()
	<-pluginEntered
	h.Clock.Advance(2 * time.Second)
	select {
	case <-ctxCanceled:
	case <-time.After(3 * time.Second):
		t.Fatal("expected Judge Node to cancel plugin Context immediately on deadline_ms")
	}
	if status := <-timeoutResCh; status != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on plugin timeout, got %d", status)
	}
	waitEventually(t, 3*time.Second, func() bool {
		return nh.Node.Pool().AvailableCredits().GetLightweightSlots() == 1
	})

	// 3. Plugin crash (panic) -> Judge Node recovers cleanly, releases lightweight Credit, increments circuit breaker, Panel returns 503!
	plug.SetHandler(func(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
		panic("simulated plugin segfault")
	})
	crashResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	crashCode := decodeErrCode(t, crashResp)
	crashResp.Body.Close()
	if crashResp.StatusCode != http.StatusServiceUnavailable || crashCode != httpapi.CodeTransientInfraError {
		t.Fatalf("expected 503 TRANSIENT_INFRA_ERROR on plugin crash, got %d %s", crashResp.StatusCode, crashCode)
	}
	waitEventually(t, 3*time.Second, func() bool {
		return nh.Node.Pool().AvailableCredits().GetLightweightSlots() == 1
	})
	if _, errs := reg.CircuitStats("builtin.objective", "1.0.0"); errs < 2 {
		t.Fatalf("expected timeout + crash to increment circuit-breaker infra failure counter (>=2), got %d", errs)
	}

	// 4. Plugin recovers -> publish succeeds, lightweight Credit returns to 1, circuit stats reset to 0!
	plug.SetHandler(func(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
		return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
	})

	// 4a. Verify Panel strictly honors lightweight Credit=0 (occupy the single slot & send urgent heartbeat -> 503 TRANSIENT_INFRA_ERROR).
	if _, err := nh.Node.Pool().Acquire("hold-lw-slot", simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT, &simulsysv1.ResourceBudget{LightweightSlots: 1}); err != nil {
		t.Fatalf("acquire lightweight slot: %v", err)
	}
	nh.Node.Agent().SendUrgentHeartbeat()
	waitEventually(t, 3*time.Second, func() bool {
		sn, ok := h.Panel.NodeControl().GetLiveNode(nh.NodeID())
		return ok && sn.AvailableCredits.GetLightweightSlots() == 0
	})
	noCreditResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	noCreditCode := decodeErrCode(t, noCreditResp)
	noCreditResp.Body.Close()
	if noCreditResp.StatusCode != http.StatusServiceUnavailable || noCreditCode != httpapi.CodeTransientInfraError {
		t.Fatalf("expected 503 TRANSIENT_INFRA_ERROR when lightweight Credit=0, got %d %s", noCreditResp.StatusCode, noCreditCode)
	}
	nh.Node.Pool().Release("hold-lw-slot")
	nh.Node.Agent().SendUrgentHeartbeat()
	waitEventually(t, 3*time.Second, func() bool {
		sn, ok := h.Panel.NodeControl().GetLiveNode(nh.NodeID())
		return ok && sn.AvailableCredits.GetLightweightSlots() == 1
	})

	okResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	okResp.Body.Close()
	if okResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 after plugin recovery, got %d", okResp.StatusCode)
	}
	waitEventually(t, 3*time.Second, func() bool {
		return nh.Node.Pool().AvailableCredits().GetLightweightSlots() == 1
	})
	if state, errs := reg.CircuitStats("builtin.objective", "1.0.0"); state != "closed" || errs != 0 {
		t.Fatalf("expected circuit stats reset after success, got state=%q errs=%d", state, errs)
	}
}
