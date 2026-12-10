package app_test

import (
 "encoding/json"
 "net/http"
 "sync"
 "testing"

 "simulsys/internal/testkit"
)

func TestPanel_DatasetWorkspaceIncrementalChanges(t *testing.T) {
 h := testkit.NewPanelHarness(t)
 admin := h.Login(t, h.AdminUsername, h.AdminPassword)
 reg := admin.DoJSON(t,http.MethodPost,"/api/v1/admin/plugins",map[string]any{"manifest":sampleObjectiveManifest("1.0.0")}); reg.Body.Close(); if reg.StatusCode != http.StatusCreated { t.Fatalf("register plugin: %d",reg.StatusCode) }
 created := admin.DoJSON(t,http.MethodPost,"/api/v1/problems",map[string]any{"title":"Workspace","plugin_id":"builtin.objective","plugin_version":"1.0.0","draft_config":validObjectiveDraftConfig("4")})
 var body struct { Problem struct { ID string `json:"id"` } `json:"problem"` }; if err := json.NewDecoder(created.Body).Decode(&body); err != nil { t.Fatal(err) }; created.Body.Close(); if created.StatusCode != http.StatusCreated { t.Fatalf("create: %d",created.StatusCode) }
 root := "/api/v1/problems/"+body.Problem.ID+"/dataset"
 send := func(endpoint string, value any) { t.Helper(); r:=admin.DoJSON(t,http.MethodPost,endpoint,value); defer r.Body.Close(); if r.StatusCode != http.StatusCreated && r.StatusCode != http.StatusOK { t.Fatalf("POST %s: %d",endpoint,r.StatusCode) } }
 send(root,map[string]any{"files":[]map[string]string{{"path":"case/one.in","content":"original"},{"path":"keep.out","content":"keep"}}})
 send(root+"/changes",map[string]any{"create_directories":[]string{"case/empty/nested"}})
 send(root+"/changes",map[string]any{"moves":[]map[string]string{{"from":"case","to":"samples"}}})
 send(root,map[string]any{"files":[]map[string]string{{"path":"samples/two.in","content":"second"}}})
 r:=admin.DoJSON(t,http.MethodGet,root+"/summary",nil)
 var summary struct { Files []struct { Path string `json:"path"`; SHA string `json:"sha256"` } `json:"files"`; Directories []string `json:"directories"` }
 if err:=json.NewDecoder(r.Body).Decode(&summary); err!=nil { t.Fatal(err) }; r.Body.Close()
 if len(summary.Files)!=3 || len(summary.Directories)!=1 || summary.Directories[0]!="samples/empty/nested" { t.Fatalf("unexpected workspace: %+v",summary) }
 file := admin.DoJSON(t,http.MethodGet,root+"/file?path=samples%2Fone.in",nil)
 var content struct { Base64 string `json:"content_base64"` }
 if err:=json.NewDecoder(file.Body).Decode(&content); err!=nil { t.Fatal(err) }; file.Body.Close()
 if file.StatusCode!=http.StatusOK || content.Base64!="b3JpZ2luYWw=" { t.Fatalf("renamed file contents: status=%d content=%q",file.StatusCode,content.Base64) }
 send(root+"/changes",map[string]any{"delete":[]string{"samples"}})
 summary.Directories = nil
 r=admin.DoJSON(t,http.MethodGet,root+"/summary",nil); if err:=json.NewDecoder(r.Body).Decode(&summary); err!=nil { t.Fatal(err) }; r.Body.Close()
 if len(summary.Files)!=1 || summary.Files[0].Path!="keep.out" || len(summary.Directories)!=0 { t.Fatalf("recursive delete lost unrelated data: %+v",summary) }
 invalid:=admin.DoJSON(t,http.MethodPost,root,map[string]any{"files":[]map[string]string{{"path":"../escape","content":"bad"}}}); invalid.Body.Close(); if invalid.StatusCode<400 { t.Fatalf("traversal accepted: %d",invalid.StatusCode) }
}

func TestPanel_DatasetWorkspaceConcurrentUploads(t *testing.T) {
 h:=testkit.NewPanelHarness(t); admin:=h.Login(t,h.AdminUsername,h.AdminPassword)
 reg:=admin.DoJSON(t,http.MethodPost,"/api/v1/admin/plugins",map[string]any{"manifest":sampleObjectiveManifest("1.0.0")}); reg.Body.Close()
 created:=admin.DoJSON(t,http.MethodPost,"/api/v1/problems",map[string]any{"title":"Concurrent","plugin_id":"builtin.objective","plugin_version":"1.0.0","draft_config":validObjectiveDraftConfig("4")})
 var body struct { Problem struct { ID string `json:"id"` } `json:"problem"` }; if err:=json.NewDecoder(created.Body).Decode(&body); err!=nil { t.Fatal(err) }; created.Body.Close()
 root:="/api/v1/problems/"+body.Problem.ID+"/dataset"
 var wg sync.WaitGroup; statuses:=make(chan int,2)
 for _, path:=range []string{"a.in","b.in"} { wg.Add(1); go func(path string) { defer wg.Done(); r:=admin.DoJSON(t,http.MethodPost,root,map[string]any{"files":[]map[string]string{{"path":path,"content":path}}}); statuses<-r.StatusCode; r.Body.Close() }(path) }; wg.Wait(); close(statuses)
 for status:=range statuses { if status!=http.StatusCreated { t.Fatalf("upload: %d",status) } }
 r:=admin.DoJSON(t,http.MethodGet,root+"/summary",nil); var summary struct { Files []struct { Path string `json:"path"` } `json:"files"` }; if err:=json.NewDecoder(r.Body).Decode(&summary); err!=nil { t.Fatal(err) }; r.Body.Close(); if len(summary.Files)!=2 || summary.Files[0].Path!="a.in" || summary.Files[1].Path!="b.in" { t.Fatalf("lost concurrent upload: %+v",summary) }
}
