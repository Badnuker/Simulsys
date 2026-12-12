package app_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"sync"
	"testing"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/service"
	"simulsys/internal/testkit"
)

func TestPanel_DatasetWorkspaceIncrementalChanges(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	reg := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	reg.Body.Close()
	if reg.StatusCode != http.StatusCreated {
		t.Fatalf("register plugin: %d", reg.StatusCode)
	}
	created := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{"title": "Workspace", "plugin_id": "builtin.objective", "plugin_version": "1.0.0", "draft_config": validObjectiveDraftConfig("4")})
	var body struct {
		Problem struct {
			ID      string `json:"id"`
			Version int64  `json:"draft_version"`
		} `json:"problem"`
	}
	responseJSON(t, created, http.StatusCreated, &body)
	root := "/api/v1/problems/" + body.Problem.ID + "/dataset"
	responseJSON(t, admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+body.Problem.ID, map[string]any{
		"expected_draft_version": body.Problem.Version, "draft_config": validObjectiveDraftConfig("4"), "dataset_case_sources": []int{},
	}), http.StatusBadRequest, nil)
	send := func(endpoint string, value any) {
		t.Helper()
		r := admin.DoJSON(t, http.MethodPost, endpoint, value)
		defer r.Body.Close()
		if r.StatusCode != http.StatusCreated && r.StatusCode != http.StatusOK {
			t.Fatalf("POST %s: %d", endpoint, r.StatusCode)
		}
	}
	send(root, map[string]any{"files": []map[string]string{{"path": "case/one.in", "content": "original"}, {"path": "keep.out", "content": "keep"}}})
	send(root+"/changes", map[string]any{"create_directories": []string{"case/empty/nested"}})
	send(root+"/changes", map[string]any{"moves": []map[string]string{{"from": "case", "to": "samples"}}})
	send(root, map[string]any{"files": []map[string]string{{"path": "samples/two.in", "content": "second"}}})
	r := admin.DoJSON(t, http.MethodGet, root+"/summary", nil)
	var summary struct {
		Files []struct {
			Path string `json:"path"`
			SHA  string `json:"sha256"`
		} `json:"files"`
		Directories []string `json:"directories"`
	}
	if err := json.NewDecoder(r.Body).Decode(&summary); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if len(summary.Files) != 3 || len(summary.Directories) != 1 || summary.Directories[0] != "samples/empty/nested" {
		t.Fatalf("unexpected workspace: %+v", summary)
	}
	file := admin.DoJSON(t, http.MethodGet, root+"/file?path=samples%2Fone.in", nil)
	var content struct {
		Base64 string `json:"content_base64"`
	}
	if err := json.NewDecoder(file.Body).Decode(&content); err != nil {
		t.Fatal(err)
	}
	file.Body.Close()
	if file.StatusCode != http.StatusOK || content.Base64 != "b3JpZ2luYWw=" {
		t.Fatalf("renamed file contents: status=%d content=%q", file.StatusCode, content.Base64)
	}
	send(root+"/changes", map[string]any{"delete": []string{"samples"}})
	summary.Directories = nil
	r = admin.DoJSON(t, http.MethodGet, root+"/summary", nil)
	if err := json.NewDecoder(r.Body).Decode(&summary); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if len(summary.Files) != 1 || summary.Files[0].Path != "keep.out" || len(summary.Directories) != 0 {
		t.Fatalf("recursive delete lost unrelated data: %+v", summary)
	}
	invalid := admin.DoJSON(t, http.MethodPost, root, map[string]any{"files": []map[string]string{{"path": "../escape", "content": "bad"}}})
	invalid.Body.Close()
	if invalid.StatusCode < 400 {
		t.Fatalf("traversal accepted: %d", invalid.StatusCode)
	}
}

func TestPanel_DatasetWorkspaceConcurrentUploads(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	reg := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	reg.Body.Close()
	created := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{"title": "Concurrent", "plugin_id": "builtin.objective", "plugin_version": "1.0.0", "draft_config": validObjectiveDraftConfig("4")})
	var body struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	if err := json.NewDecoder(created.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	created.Body.Close()
	root := "/api/v1/problems/" + body.Problem.ID + "/dataset"
	var wg sync.WaitGroup
	statuses := make(chan int, 2)
	for _, path := range []string{"a.in", "b.in"} {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			r := admin.DoJSON(t, http.MethodPost, root, map[string]any{"files": []map[string]string{{"path": path, "content": path}}})
			statuses <- r.StatusCode
			r.Body.Close()
		}(path)
	}
	wg.Wait()
	close(statuses)
	for status := range statuses {
		if status != http.StatusCreated {
			t.Fatalf("upload: %d", status)
		}
	}
	r := admin.DoJSON(t, http.MethodGet, root+"/summary", nil)
	var summary struct {
		Files []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	if err := json.NewDecoder(r.Body).Decode(&summary); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if len(summary.Files) != 2 || summary.Files[0].Path != "a.in" || summary.Files[1].Path != "b.in" {
		t.Fatalf("lost concurrent upload: %+v", summary)
	}
}

func TestPanel_DirectDataAtomicDraftSave(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	reg := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	reg.Body.Close()
	created := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{"title": "Direct", "plugin_id": "builtin.objective", "plugin_version": "1.0.0", "draft_config": validObjectiveDraftConfig("4")})
	var body struct {
		Problem struct {
			ID      string `json:"id"`
			Version int64  `json:"draft_version"`
		} `json:"problem"`
	}
	if err := json.NewDecoder(created.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	created.Body.Close()
	root := "/api/v1/problems/" + body.Problem.ID
	updates := make(chan int, 2)
	var wg sync.WaitGroup
	for _, text := range []string{"first", "second"} {
		wg.Add(1)
		go func(text string) {
			defer wg.Done()
			r := admin.DoJSON(t, http.MethodPatch, root, map[string]any{"title": text, "expected_draft_version": body.Problem.Version, "dataset_files": []map[string]string{{"path": "case/01.in", "content": text}}})
			updates <- r.StatusCode
			r.Body.Close()
		}(text)
	}
	wg.Wait()
	close(updates)
	var success, conflict int
	for status := range updates {
		if status == http.StatusOK {
			success++
		} else if status == http.StatusConflict {
			conflict++
		} else {
			t.Fatalf("unexpected status %d", status)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("success=%d conflict=%d", success, conflict)
	}
	get := admin.DoJSON(t, http.MethodGet, root, nil)
	var saved struct {
		Problem struct {
			Title   string `json:"title"`
			Version int64  `json:"draft_version"`
		} `json:"problem"`
	}
	if err := json.NewDecoder(get.Body).Decode(&saved); err != nil {
		t.Fatal(err)
	}
	get.Body.Close()
	file := admin.DoJSON(t, http.MethodGet, root+"/dataset/file?path=case%2F01.in", nil)
	var content struct {
		Base64 string `json:"content_base64"`
	}
	if err := json.NewDecoder(file.Body).Decode(&content); err != nil {
		t.Fatal(err)
	}
	file.Body.Close()
	if content.Base64 != base64.StdEncoding.EncodeToString([]byte(saved.Problem.Title)) {
		t.Fatalf("configuration and file disagree: %+v %+v", saved, content)
	}
	failed := admin.DoJSON(t, http.MethodPatch, root, map[string]any{"title": "", "expected_draft_version": saved.Problem.Version, "dataset_files": []map[string]string{{"path": "case/01.in", "content": "bad"}}})
	failed.Body.Close()
	if failed.StatusCode < 400 {
		t.Fatalf("invalid save accepted: %d", failed.StatusCode)
	}
	file = admin.DoJSON(t, http.MethodGet, root+"/dataset/file?path=case%2F01.in", nil)
	var after struct {
		Base64 string `json:"content_base64"`
	}
	if err := json.NewDecoder(file.Body).Decode(&after); err != nil {
		t.Fatal(err)
	}
	file.Body.Close()
	if after.Base64 != content.Base64 {
		t.Fatal("failed save changed dataset file")
	}
}

func TestPanel_DirectDataFailedSaveRollsBackReferences(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	reg := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	reg.Body.Close()
	created := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{"title": "Direct", "plugin_id": "builtin.objective", "plugin_version": "1.0.0", "draft_config": validObjectiveDraftConfig("4")})
	var body struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	if err := json.NewDecoder(created.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	created.Body.Close()
	root := "/api/v1/problems/" + body.Problem.ID
	folder := admin.DoJSON(t, http.MethodPost, root+"/dataset/changes", map[string]any{"create_directories": []string{"blocked"}})
	var change struct {
		Version int64 `json:"draft_version"`
	}
	if err := json.NewDecoder(folder.Body).Decode(&change); err != nil {
		t.Fatal(err)
	}
	folder.Body.Close()
	if folder.StatusCode != http.StatusOK {
		t.Fatalf("create directory: %d", folder.StatusCode)
	}
	count := func() int {
		t.Helper()
		var n int
		if err := h.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM blob_references WHERE owner_type = 'draft_dataset' AND owner_id = $1", body.Problem.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	failed := admin.DoJSON(t, http.MethodPatch, root, map[string]any{"title": "Changed", "expected_draft_version": change.Version, "dataset_files": []map[string]string{{"path": "blocked", "content": "failed save content"}}})
	failed.Body.Close()
	if failed.StatusCode < 400 {
		t.Fatalf("collision accepted: %d", failed.StatusCode)
	}
	if got := count(); got != before {
		t.Fatalf("failed save retained references: before=%d after=%d", before, got)
	}
	get := admin.DoJSON(t, http.MethodGet, root, nil)
	var after struct {
		Problem struct {
			Title   string `json:"title"`
			Version int64  `json:"draft_version"`
		} `json:"problem"`
	}
	if err := json.NewDecoder(get.Body).Decode(&after); err != nil {
		t.Fatal(err)
	}
	get.Body.Close()
	if after.Problem.Title != "Direct" || after.Problem.Version != change.Version {
		t.Fatalf("failed save changed draft: %+v", after.Problem)
	}
}

type oiWorkspaceResponse struct {
	Problem service.ProblemAuthoringView `json:"problem"`
}

func createOIWorkspace(t *testing.T, admin *testkit.CookieClient, config any) string {
	t.Helper()
	var created oiWorkspaceResponse
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "OI workspace", "plugin_id": "plugin.oi_coding", "plugin_version": "1.0.0", "draft_config": config,
	}), http.StatusCreated, &created)
	return "/api/v1/problems/" + created.Problem.ID.String()
}

func TestPanel_OIDatasetCaseRemap(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerOICodingManifest(t, admin)
	root := createOIWorkspace(t, admin, map[string]any{})
	dataset := root + "/dataset"
	read := func() service.ProblemAuthoringView {
		t.Helper()
		var saved oiWorkspaceResponse
		responseJSON(t, admin.DoJSON(t, http.MethodGet, root, nil), http.StatusOK, &saved)
		return saved.Problem
	}
	uploadOIDataset(t, h, admin, root[len("/api/v1/problems/"):], map[string]string{
		"dataset.json": `{"cases":[{"points":30},{"points":70}]}`,
		"cases/1.in":   "a", "cases/1.out": "A", "cases/2.in": "b", "cases/2.out": "B",
		"checker/run": "executable",
	})
	checkFiles := func(pairs ...string) {
		t.Helper()
		var summary service.DatasetSummaryView
		responseJSON(t, admin.DoJSON(t, http.MethodGet, dataset+"/summary", nil), http.StatusOK, &summary)
		want := map[string]string{"checker/run": fmt.Sprintf("%x", sha256.Sum256([]byte("executable")))}
		for i, text := range pairs {
			ext := []string{"in", "out"}[i%2]
			want[fmt.Sprintf("cases/%d.%s", i/2+1, ext)] = fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
		}
		got := map[string]string{}
		for _, file := range summary.Files {
			got[file.Path] = file.SHA256
		}
		if !maps.Equal(got, want) {
			t.Fatalf("workspace after save: got %v, want %v", got, want)
		}
	}
	initialVersion := read().DraftVersion
	version := initialVersion
	save := func(patch map[string]any) {
		t.Helper()
		patch["expected_draft_version"] = version
		var saved oiWorkspaceResponse
		responseJSON(t, admin.DoJSON(t, http.MethodPatch, root, patch), http.StatusOK, &saved)
		if saved.Problem.DraftVersion != version+1 {
			t.Fatalf("save advanced draft version from %d to %d", version, saved.Problem.DraftVersion)
		}
		version = saved.Problem.DraftVersion
	}
	one := map[string]string{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}
	two := map[string]string{"id": "2", "input": "cases/2.in", "output": "cases/2.out"}
	three := map[string]string{"id": "3", "input": "cases/3.in", "output": "cases/3.out"}
	grouped := map[string]any{"subtasks": []map[string]any{
		{"id": "alpha", "cases": []any{one}}, {"id": "beta", "cases": []any{two}},
	}}
	save(map[string]any{"draft_config": grouped, "dataset_case_sources": []int{2, 1}})
	checkFiles("b", "B", "a", "A")
	var savedConfig struct {
		Subtasks []struct {
			Cases []map[string]string `json:"cases"`
		} `json:"subtasks"`
	}
	if err := json.Unmarshal(read().DraftConfig, &savedConfig); err != nil {
		t.Fatal(err)
	}
	if groups := savedConfig.Subtasks; len(groups) != 2 || len(groups[1].Cases) != 1 || !maps.Equal(groups[1].Cases[0], two) {
		t.Fatalf("globally numbered subtask cases did not persist: %+v", savedConfig)
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPatch, root, map[string]any{
		"draft_config": grouped, "dataset_case_sources": []int{2, 1}, "expected_draft_version": initialVersion,
	}), http.StatusConflict, nil)
	checkFiles("b", "B", "a", "A")

	save(map[string]any{
		"draft_config": map[string]any{"cases": []any{one, two, three}}, "dataset_case_sources": []int{1, 0, 2},
		"dataset_files": []map[string]string{
			{"path": "cases/2.in", "content": "c"}, {"path": "cases/2.out", "content": ""},
			{"path": "cases/3.in", "content": "edited"},
		},
	})
	checkFiles("b", "B", "c", "", "edited", "A")
	save(map[string]any{"draft_config": grouped, "dataset_case_sources": []int{3, 1}})
	checkFiles("edited", "A", "b", "B")
	save(map[string]any{"title": "Metadata only"})
	checkFiles("edited", "A", "b", "B")

	// Force the SQL draft update to fail after staging and pinning new data.
	reserved := "taken"
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"slug": reserved, "title": "Other", "plugin_id": "plugin.oi_coding", "plugin_version": "1.0.0",
	}), http.StatusCreated, nil)
	before := read()
	countRefs := func() int {
		t.Helper()
		var n int
		if err := h.DB.Pool.QueryRow(context.Background(),
			"SELECT count(*) FROM blob_references WHERE owner_type = 'draft_dataset' AND owner_id = $1",
			before.ID.String()).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	refs := countRefs()
	responseJSON(t, admin.DoJSON(t, http.MethodPatch, root, map[string]any{
		"slug": reserved, "expected_draft_version": version, "draft_config": map[string]any{"cases": []any{one}},
		"dataset_case_sources": []int{2}, "dataset_files": []map[string]string{{"path": "cases/1.out", "content": "uncommitted"}},
	}), http.StatusConflict, nil)
	if after := read(); after.DraftVersion != version || string(after.DraftConfig) != string(before.DraftConfig) || countRefs() != refs {
		t.Fatalf("rejected save changed config, version or references: %+v", after)
	}
	checkFiles("edited", "A", "b", "B")
	save(map[string]any{"draft_config": map[string]any{"cases": []any{}}, "dataset_case_sources": []int{}})
	checkFiles()
}

func buildWorkspaceZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var body bytes.Buffer
	z := zip.NewWriter(&body)
	for name, text := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, text); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

func TestPanel_OIDatasetPackageRoundTripAtQuota(t *testing.T) {
	const fileLimit, byteLimit = 2, 11
	h := testkit.NewPanelHarness(t, testkit.WithPanelOptions(app.WithBlobQuotas(blobstore.Quotas{
		MaxDatasetFiles: fileLimit, MaxDatasetTotalBytes: byteLimit,
	})))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerOICodingManifest(t, admin)
	source := createOIWorkspace(t, admin, map[string]any{})
	read := func(root string) service.ProblemAuthoringView {
		t.Helper()
		var current oiWorkspaceResponse
		responseJSON(t, admin.DoJSON(t, http.MethodGet, root, nil), http.StatusOK, &current)
		return current.Problem
	}
	var saved oiWorkspaceResponse
	responseJSON(t, admin.DoJSON(t, http.MethodPatch, source, map[string]any{
		"expected_draft_version": read(source).DraftVersion,
		"draft_config": map[string]any{"cases": []map[string]any{
			{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 75, "visibility": "hidden"},
		}},
		"dataset_case_sources": []int{0},
		"dataset_files": []map[string]string{
			{"path": "cases/1.in", "content": "input"}, {"path": "cases/1.out", "content": "answer"},
		},
	}), http.StatusOK, &saved)

	var summary service.DatasetSummaryView
	responseJSON(t, admin.DoJSON(t, http.MethodGet, source+"/dataset/summary", nil), http.StatusOK, &summary)
	if summary.FileCount != fileLimit || summary.TotalBytes != byteLimit {
		t.Fatalf("test source did not fill dataset quota: %+v", summary)
	}

	reg := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	responseJSON(t, reg, http.StatusCreated, nil)
	var ordinary oiWorkspaceResponse
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Ordinary workspace", "plugin_id": "builtin.objective", "plugin_version": "1.0.0",
		"draft_config": validObjectiveDraftConfig("4"),
	}), http.StatusCreated, &ordinary)
	ordinaryRoot := "/api/v1/problems/" + ordinary.Problem.ID.String()

	for _, format := range []struct {
		name        string
		contentType string
		build       func(*testing.T, map[string]string) []byte
	}{
		{name: "tar", contentType: "application/x-tar", build: buildTestTar},
		{name: "zip", contentType: "application/zip", build: buildWorkspaceZip},
	} {
		t.Run(format.name, func(t *testing.T) {
			target := createOIWorkspace(t, admin, map[string]any{})
			version := read(target).DraftVersion
			export := admin.DoJSON(t, http.MethodGet, source+fmt.Sprintf("/dataset?package_version=%d&format=%s", saved.Problem.DraftVersion, format.name), nil)
			if export.StatusCode != http.StatusOK {
				responseJSON(t, export, http.StatusOK, nil)
			}
			archive, err := io.ReadAll(export.Body)
			export.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			upload := func(root string, version int64, archive []byte) *http.Response {
				t.Helper()
				return doRawDataReq(t, http.MethodPost, h.BaseURL()+root+fmt.Sprintf("/dataset?expected_draft_version=%d", version), archive, map[string]string{
					httpapi.CSRFHeaderName: admin.CSRFToken, "Content-Type": format.contentType,
				}, []*http.Cookie{admin.SessionCookie, admin.CSRFCookie})
			}
			var imported struct {
				Digest    string `json:"dataset_digest"`
				FileCount int    `json:"file_count"`
				Bytes     int64  `json:"total_bytes"`
				Version   int64  `json:"draft_version"`
			}
			responseJSON(t, upload(target, version, archive), http.StatusCreated, &imported)
			if imported.Digest != summary.DatasetDigest || imported.FileCount != fileLimit || imported.Bytes != byteLimit || imported.Version != version+1 {
				t.Fatalf("package round trip changed the dataset or version: %+v", imported)
			}
			var config struct {
				Cases []struct {
					ID, Input, Output, Visibility string
					Points                        float64
				}
			}
			if err := json.Unmarshal(read(target).DraftConfig, &config); err != nil {
				t.Fatal(err)
			}
			if len(config.Cases) != 1 || config.Cases[0].ID != "1" || config.Cases[0].Input != "cases/1.in" ||
				config.Cases[0].Output != "cases/1.out" || config.Cases[0].Visibility != "hidden" || config.Cases[0].Points != 75 {
				t.Fatalf("package round trip changed case bindings or scoring: %+v", config)
			}

			files := map[string]string{"dataset.json": `{"cases":[{"points":75}]}`, "cases/1.in": "input", "cases/1.out": "answer"}
			files["extra.txt"] = ""
			responseJSON(t, upload(target, imported.Version, format.build(t, files)), http.StatusRequestEntityTooLarge, nil)
			delete(files, "extra.txt")
			files["cases/1.out"] = "too big"
			responseJSON(t, upload(target, imported.Version, format.build(t, files)), http.StatusRequestEntityTooLarge, nil)
			responseJSON(t, upload(ordinaryRoot, ordinary.Problem.DraftVersion, archive), http.StatusRequestEntityTooLarge, nil)
		})
	}
}

func TestPanel_OIDatasetZipImport(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerOICodingManifest(t, admin)
	root := createOIWorkspace(t, admin, map[string]any{})
	var initial oiWorkspaceResponse
	responseJSON(t, admin.DoJSON(t, http.MethodGet, root, nil), http.StatusOK, &initial)
	upload := func(version int64, extra string, status int) {
		t.Helper()
		files := map[string]string{
			"dataset.json": `{"cases":[{"points":100}]}`,
			"cases/1.in":   "input", "cases/1.out": "answer",
		}
		if extra != "" {
			files[extra] = ""
		}
		res := doRawDataReq(t, http.MethodPost, h.BaseURL()+root+fmt.Sprintf("/dataset?expected_draft_version=%d", version), buildWorkspaceZip(t, files), map[string]string{
			httpapi.CSRFHeaderName: admin.CSRFToken, "Content-Type": "application/zip",
		}, []*http.Cookie{admin.SessionCookie, admin.CSRFCookie})
		responseJSON(t, res, status, nil)
	}
	upload(initial.Problem.DraftVersion, "", http.StatusCreated)
	responseJSON(t, admin.DoJSON(t, http.MethodGet, root+fmt.Sprintf("/dataset?package_version=%d", initial.Problem.DraftVersion), nil), http.StatusConflict, nil)
	for _, name := range []string{"../escape.txt", "dataset.json/helper.cpp", "tools/dataset.json", "tools/DaTaSeT.JSON/", "DaTaSeT.JSON"} {
		upload(initial.Problem.DraftVersion+1, name, http.StatusBadRequest)
	}
	var summary service.DatasetSummaryView
	responseJSON(t, admin.DoJSON(t, http.MethodGet, root+"/dataset/summary", nil), http.StatusOK, &summary)
	if len(summary.Files) != 2 || summary.Files[0].Path != "cases/1.in" || summary.Files[1].Path != "cases/1.out" {
		t.Fatalf("unexpected imported files: %+v", summary.Files)
	}
}

func TestPanel_OIDatasetRejectsInvalidMutations(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerOICodingManifest(t, admin)
	one := map[string]string{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}
	two := map[string]string{"id": "2", "input": "cases/2.in", "output": "cases/2.out"}
	config := map[string]any{"judge_mode": "interactive", "cases": []any{one}}
	root := createOIWorkspace(t, admin, config)
	dataset := root + "/dataset"
	legacy := map[string]any{"cases": []any{map[string]string{"id": "1", "input": "old.in", "output": "old.out"}}}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"plugin_id": "plugin.oi_coding", "plugin_version": "1.0.0", "draft_config": legacy,
	}), http.StatusBadRequest, nil)
	responseJSON(t, admin.DoJSON(t, http.MethodPatch, root, map[string]any{
		"draft_config": legacy,
	}), http.StatusBadRequest, nil)
	var original oiWorkspaceResponse
	responseJSON(t, admin.DoJSON(t, http.MethodGet, root, nil), http.StatusOK, &original)
	archive := func(version int64, files map[string]string) *http.Response {
		t.Helper()
		return doRawDataReq(t, http.MethodPost, h.BaseURL()+dataset+fmt.Sprintf("?expected_draft_version=%d", version), buildTestTar(t, files), map[string]string{
			httpapi.CSRFHeaderName: admin.CSRFToken, "Content-Type": "application/x-tar",
		}, []*http.Cookie{admin.SessionCookie, admin.CSRFCookie})
	}
	var bound struct {
		Version int64  `json:"draft_version"`
		Digest  string `json:"dataset_digest"`
	}
	const flat = `{"cases":[{"points":100}]}`
	responseJSON(t, archive(original.Problem.DraftVersion, map[string]string{
		"dataset.json": flat, "cases/1.in": "a", "cases/1.out": "A", "tools/interactor.cpp": "source",
	}), http.StatusCreated, &bound)
	for name, files := range map[string]map[string]string{
		"legacy output":      {"dataset.json": flat, "cases/1.in": "a", "cases/1.ans": "A"},
		"not paired":         {"dataset.json": flat, "cases/1.in": "a"},
		"gap":                {"dataset.json": flat, "cases/1.in": "a", "cases/1.out": "A", "cases/3.in": "c", "cases/3.out": "C"},
		"nested":             {"dataset.json": flat, "cases/1.in": "a", "cases/1.out": "A", "cases/sub/x": "bad"},
		"descriptor prefix":  {"dataset.json": flat, "cases/1.in": "a", "cases/1.out": "A", "dataset.json/helper.cpp": "bad"},
		"nested descriptor":  {"dataset.json": flat, "cases/1.in": "a", "cases/1.out": "A", "tools/DaTaSeT.JSON": "bad"},
		"stray":              {"dataset.json": flat, "cases/1.in": "a", "cases/1.out": "A", "other/a.in": "bad"},
		"missing descriptor": {"cases/1.in": "a", "cases/1.out": "A"},
		"wrong count":        {"dataset.json": `{"subtasks":[{"id":"a","count":2,"points":100}]}`, "cases/1.in": "new", "cases/1.out": "answer"},
	} {
		t.Run("archive "+name, func(t *testing.T) { responseJSON(t, archive(bound.Version, files), http.StatusBadRequest, nil) })
	}

	responseJSON(t, archive(original.Problem.DraftVersion, map[string]string{
		"dataset.json": flat, "cases/1.in": "new", "cases/1.out": "answer",
	}), http.StatusConflict, nil)
	responseJSON(t, admin.DoJSON(t, http.MethodPost, dataset, map[string]any{
		"files": []map[string]string{{"path": "cases/1.in", "content": "new"}, {"path": "cases/1.out", "content": "answer"}},
	}), http.StatusBadRequest, nil)
	responseJSON(t, admin.DoJSON(t, http.MethodPost, dataset+"/changes", map[string]any{
		"create_directories": []string{"cases/1.in"},
	}), http.StatusBadRequest, nil)

	for _, name := range []string{"cases/2.in", "cases/01.in", "legacy.ans", "other/sample.out", "cases/checker.cpp"} {
		files := []map[string]string{{"path": name, "content": "invalid"}}
		responseJSON(t, admin.DoJSON(t, http.MethodPost, dataset, map[string]any{"files": files}), http.StatusBadRequest, nil)
		responseJSON(t, admin.DoJSON(t, http.MethodPatch, root, map[string]any{
			"expected_draft_version": bound.Version, "dataset_files": files,
		}), http.StatusBadRequest, nil)
	}
	for _, change := range []map[string]any{
		{"delete": []string{"cases"}},
		{"delete": []string{"cases/1.in", "cases/1.out"}},
		{"moves": []map[string]string{{"from": "cases/1.in", "to": "input.txt"}, {"from": "cases/1.out", "to": "output.txt"}}},
		{"moves": []map[string]string{{"from": "tools/interactor.cpp", "to": "cases/interactor.cpp"}}},
	} {
		responseJSON(t, admin.DoJSON(t, http.MethodPost, dataset+"/changes", change), http.StatusBadRequest, nil)
	}

	both := []map[string]string{{"path": "cases/1.in", "content": "new"}, {"path": "cases/1.out", "content": "new"}}
	for name, patch := range map[string]map[string]any{
		"missing version": {"dataset_case_sources": []int{1}, "draft_config": config},
		"missing config":  {"dataset_case_sources": []int{1}, "expected_draft_version": bound.Version},
		"null config":     {"dataset_case_sources": []int{}, "expected_draft_version": bound.Version, "draft_config": nil},
	} {
		t.Run(name, func(t *testing.T) {
			responseJSON(t, admin.DoJSON(t, http.MethodPatch, root, patch), http.StatusBadRequest, nil)
		})
	}
	for name, patch := range map[string]map[string]any{
		"null sources": {"dataset_case_sources": nil},
		"null entry":   {"dataset_case_sources": []any{nil}, "dataset_files": both},
		"negative":     {"dataset_case_sources": []int{-1}},
		"nonexistent":  {"dataset_case_sources": []int{2}, "dataset_files": both},
		"duplicate":    {"dataset_case_sources": []int{1, 1}, "draft_config": map[string]any{"cases": []any{one, two}}},
		"count":        {"dataset_case_sources": []int{}},
		"missing pair": {"dataset_case_sources": []int{0}},
		"fresh half":   {"dataset_case_sources": []int{0}, "dataset_files": both[:1]},
		"extra pair": {"dataset_case_sources": []int{1}, "dataset_files": []map[string]string{
			{"path": "cases/2.in", "content": "b"}, {"path": "cases/2.out", "content": "B"},
		}},
		"duplicate path": {"dataset_case_sources": []int{1}, "dataset_files": []any{both[0], both[0]}},
		"bad id": {"dataset_case_sources": []int{1}, "draft_config": map[string]any{
			"cases": []any{map[string]string{"id": "01", "input": "cases/1.in", "output": "cases/1.out"}},
		}},
		"bad path": {"dataset_case_sources": []int{1}, "draft_config": map[string]any{
			"cases": []any{map[string]string{"id": "1", "input": "cases/1.in", "output": "cases/1.ans"}},
		}},
		"subtask restart": {"dataset_case_sources": []int{1, 0}, "draft_config": map[string]any{
			"subtasks": []any{map[string]any{"cases": []any{one}}, map[string]any{"cases": []any{one}}},
		}, "dataset_files": []map[string]string{{"path": "cases/2.in"}, {"path": "cases/2.out"}}},
	} {
		t.Run(name, func(t *testing.T) {
			patch["expected_draft_version"] = bound.Version
			if _, ok := patch["draft_config"]; !ok {
				patch["draft_config"] = config
			}
			responseJSON(t, admin.DoJSON(t, http.MethodPatch, root, patch), http.StatusBadRequest, nil)
		})
	}
	var after oiWorkspaceResponse
	responseJSON(t, admin.DoJSON(t, http.MethodGet, root, nil), http.StatusOK, &after)
	if p := after.Problem; p.DraftVersion != bound.Version || p.DraftDatasetDigest == nil || *p.DraftDatasetDigest != bound.Digest {
		t.Fatalf("invalid mutation changed draft: %+v", p)
	}
}
