package broker_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/criyle/go-judge/pb"

	"simulsys/internal/node/broker"
	"simulsys/internal/testkit/fakegojudge"
)

func TestGRPCSidecarClient_FileLifecyclePingAndExec(t *testing.T) {
	srv, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fakegojudge: %v", err)
	}
	defer srv.Close()

	client, err := broker.NewGRPCSidecarClient(srv.Addr())
	if err != nil {
		t.Fatalf("NewGRPCSidecarClient(%q): %v", srv.Addr(), err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Ping succeeds when healthy.
	if err := client.Ping(ctx); err != nil {
		t.Fatalf("Ping healthy sidecar: %v", err)
	}

	// 2. FileAdd / FileGet / FileDelete round-trip.
	payload := []byte("compiled-binary-payload")
	fid, err := client.FileAdd(ctx, "main", payload)
	if err != nil {
		t.Fatalf("FileAdd: %v", err)
	}
	if fid == "" {
		t.Fatal("expected non-empty file ID")
	}
	gotName, gotBytes, err := client.FileGet(ctx, fid)
	if err != nil {
		t.Fatalf("FileGet: %v", err)
	}
	if gotName != "main" || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("FileGet mismatch: name=%q bytes=%q", gotName, gotBytes)
	}

	// 3. Exec succeeds referencing cached file.
	execResp, err := client.Exec(ctx, pb.Request_builder{
		RequestID: "req-1",
		Cmd: []*pb.Request_CmdType{
			pb.Request_CmdType_builder{
				Args: []string{"./main"},
				CopyIn: map[string]*pb.Request_File{
					"main": pb.Request_File_builder{
						Cached: pb.Request_CachedFile_builder{FileID: fid}.Build(),
					}.Build(),
				},
			}.Build(),
		},
	}.Build())
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	if len(execResp.GetResults()) != 1 || execResp.GetResults()[0].GetStatus() != pb.Response_Result_Accepted {
		t.Fatalf("unexpected Exec response: %+v", execResp)
	}

	// 4. FileDelete is idempotent (second delete does not fail).
	if err := client.FileDelete(ctx, fid); err != nil {
		t.Fatalf("FileDelete: %v", err)
	}
	if err := client.FileDelete(ctx, fid); err != nil {
		t.Fatalf("idempotent FileDelete: %v", err)
	}
	if srv.FileStore().LiveCount() != 0 {
		t.Fatalf("expected 0 live files in fake go-judge, got %d", srv.FileStore().LiveCount())
	}

	// 5. Ping fails when sidecar becomes unhealthy, then recovers.
	srv.SetHealthy(false)
	if err := client.Ping(ctx); err == nil {
		t.Fatal("expected Ping to fail when sidecar unhealthy")
	}
	srv.SetHealthy(true)
	if err := client.Ping(ctx); err != nil {
		t.Fatalf("expected Ping to recover: %v", err)
	}
}
