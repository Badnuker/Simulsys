package app_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"testing"
	"time"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/service"
	"simulsys/internal/testkit"
)

func picture(t *testing.T, shade uint8) []byte {
	t.Helper()
	pic := image.NewGray(image.Rect(0, 0, 1, 1))
	pic.SetGray(0, 0, color.Gray{Y: shade})
	var buf bytes.Buffer
	if err := png.Encode(&buf, pic); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uploadPicture(t *testing.T, e *assessEnv, actor *testkit.CookieClient, id string, data []byte, status int) string {
	t.Helper()
	resp := doRawDataReq(t, http.MethodPost, e.h.BaseURL()+"/data/v1/problems/"+id+"/images", data,
		map[string]string{"Content-Type": "image/png", httpapi.CSRFHeaderName: actor.CSRFToken}, []*http.Cookie{actor.SessionCookie, actor.CSRFCookie})
	var result struct {
		SHA string `json:"sha256"`
	}
	responseJSON(t, resp, status, &result)
	return result.SHA
}

func readPicture(t *testing.T, actor *testkit.CookieClient, path string, expected []byte) {
	t.Helper()
	resp := actor.DoJSON(t, http.MethodGet, path, nil)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if expected == nil {
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected no access to %s: %d", path, resp.StatusCode)
		}
		return
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || !bytes.Equal(expected, data) {
		t.Fatalf("wrong picture at %s: %d %q", path, resp.StatusCode, data)
	}
}

func pictureMD(sha string) string { return "![Diagram](problem-image:" + sha + ")" }

func TestProblemImagesDraftOwnershipAndUndo(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	id := createSubjectiveProblem(t, e, subjectiveConfig)
	other := createSubjectiveProblem(t, e, subjectiveConfig)
	img := picture(t, 1)
	uploadPicture(t, e, e.stuA, id, img, http.StatusForbidden)
	uploadPicture(t, e, e.inst2, id, []byte("<svg/>"), http.StatusBadRequest)
	sha := uploadPicture(t, e, e.inst2, id, img, http.StatusCreated)
	unused := uploadPicture(t, e, e.inst2, id, picture(t, 2), http.StatusCreated)
	path := "/data/v1/problems/" + id + "/images/"
	readPicture(t, e.inst2, path+sha, img)
	readPicture(t, e.inst1, path+sha, nil)
	readPicture(t, e.stuA, path+sha, nil)
	readPicture(t, e.inst2, "/data/v1/problems/"+other+"/images/"+sha, nil)
	patch := func(problem, stem string, status int) {
		t.Helper()
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+problem, map[string]any{"statement_md": stem}), status, nil)
	}
	patch(other, pictureMD(sha), http.StatusBadRequest)
	patch(id, pictureMD(sha), http.StatusOK)
	patch(id, "Removed", http.StatusOK)
	readPicture(t, e.inst2, path+sha, img)
	patch(id, pictureMD(sha), http.StatusOK)
	e.h.Clock.Advance(8 * 24 * time.Hour)
	e.inst2 = e.h.Login(t, "inst2", "InstPass123!")
	e.admin = e.h.Login(t, e.h.AdminUsername, e.h.AdminPassword)
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil), http.StatusOK, nil)
	readPicture(t, e.inst2, path+sha, img)
	readPicture(t, e.inst2, path+unused, nil)
	assertCorruptDownloadAborted(t, e, e.inst2, path+sha, sha)
}

func TestProblemImagesPrivateGroupMember(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	id := createSubjectiveProblem(t, e, subjectiveConfig)
	diagram := picture(t, 6)
	sha := uploadPicture(t, e, e.inst2, id, diagram, http.StatusCreated)
	secret := uploadPicture(t, e, e.inst2, id, picture(t, 7), http.StatusCreated)
	api := "/api/v1/problems/" + id
	config := sampleValidSubjectiveConfig()
	config["manual_grading"] = map[string]any{"mode": "holistic", "max_points": 10, "grading_notes_md": pictureMD(secret)}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, api, map[string]any{"visibility": "private", "statement_md": pictureMD(sha) + " `" + pictureMD(secret) + "`", "draft_config": config}), http.StatusOK, nil)
	rev := e.publish(t, e.inst2, id)
	readPicture(t, e.stuA, "/data/v1/problems/"+id+"/revisions/"+rev+"/images/"+sha, nil)
	var group struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{"problem_kind": "group", "title": "Diagrams", "visibility": "public"}), http.StatusCreated, &group)
	gid := group.Problem.ID
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+gid+"/group/members", map[string]any{
		"expected_draft_version": group.Problem.DraftVersion, "members": []map[string]any{{"member_id": "first", "source_problem_id": id, "pinned_source_revision_id": rev, "points": 10}},
	}), http.StatusOK, &group)
	var inline service.CreateInlineGroupMembersResult
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+gid+"/group/inline-members", map[string]any{
		"expected_draft_version": group.Problem.DraftVersion, "items": []map[string]any{{"member_id": "second", "title": "Second diagram", "plugin_id": "builtin.subjective", "plugin_version": "1.0.0", "statement_md": "Before insertion", "points": 10, "draft_config": sampleValidSubjectiveConfig()}},
	}), http.StatusCreated, &inline)
	child := inline.Problem.GroupMembers[1].SourceProblemID.String()
	image2 := picture(t, 8)
	digest2 := uploadPicture(t, e, e.inst2, child, image2, http.StatusCreated)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+child, map[string]any{"statement_md": pictureMD(digest2)}), http.StatusOK, nil)
	frozen := e.publish(t, e.inst2, gid)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, api, map[string]any{"statement_md": "Changed", "draft_config": sampleValidSubjectiveConfig()}), http.StatusOK, nil)
	e.publish(t, e.inst2, id)
	e.h.Clock.Advance(8 * 24 * time.Hour)
	e.stuA = e.h.Login(t, "stua", "StuPass123!")
	e.admin = e.h.Login(t, e.h.AdminUsername, e.h.AdminPassword)
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil), http.StatusOK, nil)
	prefix := "/data/v1/problems/" + gid + "/revisions/" + frozen + "/images/"
	readPicture(t, e.stuA, prefix+sha+"?member_id=first", diagram)
	readPicture(t, e.stuA, prefix+sha+"?member_id=second", nil)
	readPicture(t, e.stuA, prefix+digest2+"?member_id=second", image2)
	readPicture(t, e.stuA, prefix+digest2+"?member_id=first", nil)
	readPicture(t, e.stuA, prefix+sha, nil)
	readPicture(t, e.stuA, prefix+secret+"?member_id=first", nil)
	readPicture(t, e.stuA, prefix+secret+"?member_id=first&view=author", nil)
	readPicture(t, e.admin, prefix+secret+"?member_id=first&view=author", nil)
}

func TestProblemImagesScoringLevels(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	id := createSubjectiveProblem(t, e, subjectiveConfig)
	active, inactive := picture(t, 11), picture(t, 12)
	on := uploadPicture(t, e, e.inst2, id, active, http.StatusCreated)
	off := uploadPicture(t, e, e.inst2, id, inactive, http.StatusCreated)
	item := func(key, digest string, enabled bool) map[string]any {
		return map[string]any{"id": key, "label": key, "max_points": 5, "levels_enabled": enabled,
			"levels": []any{map[string]any{"id": "full", "label": "Correct", "score": 5, "criteria_md": pictureMD(digest)}}}
	}
	cfg := map[string]any{"answer_mode": "online", "manual_grading": map[string]any{"mode": "analytic",
		"rubric": []any{item("proof", on, true), item("result", off, false)}}}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+id, map[string]any{"draft_config": cfg}), http.StatusOK, nil)
	e.publish(t, e.inst2, id)
	aid := e.createAssessment(t, e.inst1, nil)
	path := "/data/v1/assessments/" + aid + "/items/" + e.mountItem(t, e.inst1, aid, id, 10, nil) + "/images/"
	startAssessment(t, e.stuA, "/api/v1/assessments/"+aid)
	readPicture(t, e.inst1, path+on, active)
	readPicture(t, e.inst1, path+off, nil)
	readPicture(t, e.stuA, path+on, nil)
	e.h.Clock.Advance(8 * 24 * time.Hour)
	e.admin = e.h.Login(t, e.h.AdminUsername, e.h.AdminPassword)
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil), http.StatusOK, nil)
	readPicture(t, e.admin, "/data/v1/problems/"+id+"/images/"+off, inactive)
}

func TestProblemImagesFrozenVisibility(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	id := createSubjectiveProblem(t, e, subjectiveConfig)
	api := "/api/v1/problems/" + id
	diagram, example, rubric := picture(t, 3), picture(t, 4), picture(t, 5)
	shared := uploadPicture(t, e, e.inst2, id, diagram, http.StatusCreated)
	answer := uploadPicture(t, e, e.inst2, id, example, http.StatusCreated)
	notes := uploadPicture(t, e, e.inst2, id, rubric, http.StatusCreated)
	cfg := map[string]any{"answer_mode": "online", "manual_grading": map[string]any{"mode": "holistic", "max_points": 10, "reference_answer_md": pictureMD(answer), "grading_notes_md": pictureMD(shared) + pictureMD(notes)}}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, api, map[string]any{"statement_md": pictureMD(shared), "draft_config": cfg}), http.StatusOK, nil)
	rev := e.publish(t, e.inst2, id)
	prefix := "/data/v1/problems/" + id + "/revisions/" + rev + "/images/"
	readPicture(t, e.stuA, prefix+shared, diagram)
	readPicture(t, e.stuA, prefix+answer, nil)
	readPicture(t, e.stuA, prefix+notes, nil)
	readPicture(t, e.inst2, prefix+notes, nil)
	readPicture(t, e.inst2, prefix+notes+"?view=author", rubric)
	readPicture(t, e.inst1, prefix+notes+"?view=author", nil)
	readPicture(t, e.stuA, prefix+answer+"?view=author", nil)
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "full_feedback"})
	item := e.mountItem(t, e.inst1, aid, id, 10, nil)
	limit := e.mountItem(t, e.inst1, aid, id, 10, map[string]any{"policy_overrides": map[string]any{"during_assessment": "score_and_verdict_only"}})
	activity := "/api/v1/assessments/" + aid
	startAssessment(t, e.stuA, activity)
	itemPath := "/data/v1/assessments/" + aid + "/items/" + item + "/images/"
	readPicture(t, e.stuA, itemPath+shared, diagram)
	readPicture(t, e.stuA, itemPath+notes, nil)
	readPicture(t, e.stuA, itemPath+answer, nil)
	readPicture(t, e.inst1, itemPath+notes, rubric)
	readPicture(t, e.inst1, itemPath+answer, example)
	for _, target := range []string{item, limit} {
		blank := submitSubjective(t, e.stuA, activity+"/items/"+target, "")
		feedback := waitForEvaluationStatus(t, e.stuA, blank, "Completed")
		blankImage := "/data/v1/evaluations/" + feedback.ID.String() + "/problem-images/" + answer
		if target == limit {
			if feedback.Report != nil && feedback.Report.ReferenceAnswerMD != "" {
				t.Fatal("score-only feedback disclosed the reference answer")
			}
			readPicture(t, e.stuA, blankImage, nil)
		} else {
			if feedback.Report == nil || feedback.Report.ReferenceAnswerMD != pictureMD(answer) {
				t.Fatalf("missing reference for automatic zero: %+v", feedback.Report)
			}
			readPicture(t, e.stuA, blankImage, example)
		}
		sub := submitSubjective(t, e.stuA, activity+"/items/"+target, "My explanation")
		waitForEvaluationStatus(t, e.inst1, sub, "AwaitingReview")
		evaluation := sub.Evaluation.ID.String()
		history := "/data/v1/evaluations/" + evaluation + "/problem-images/"
		readPicture(t, e.stuA, history+answer, nil)
		responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+evaluation+"/reviews", map[string]any{"kind": "initial_review", "score": 8}), http.StatusCreated, nil)
		readPicture(t, e.stuB, history+answer, nil)
		readPicture(t, e.stuA, history+notes, nil)
		if target == limit {
			readPicture(t, e.stuA, history+answer, nil)
			continue
		}
		readPicture(t, e.stuA, history+answer, example)
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, api, map[string]any{"statement_md": "Temporary"}), http.StatusOK, nil)
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, api+"/draft/discard", map[string]any{"latest_revision_id": rev}), http.StatusOK, nil)
		restored := e.publish(t, e.inst2, id)
		readPicture(t, e.stuA, "/data/v1/problems/"+id+"/revisions/"+restored+"/images/"+shared, diagram)
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, api, map[string]any{"statement_md": "Next", "draft_config": sampleValidSubjectiveConfig()}), http.StatusOK, nil)
		latest := e.publish(t, e.inst2, id)
		readPicture(t, e.stuA, "/data/v1/problems/"+id+"/revisions/"+latest+"/images/"+shared, nil)
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, api+"/revisions/"+rev+"/archive", nil), http.StatusOK, nil)
		readPicture(t, e.stuA, prefix+shared, nil)
		readPicture(t, e.stuA, history+shared, diagram)
		readPicture(t, e.stuA, history+answer, example)
	}
}
