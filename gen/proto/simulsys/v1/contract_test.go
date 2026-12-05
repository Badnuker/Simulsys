package simulsysv1_test

import (
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/proto"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

func TestFrozenV1ProtobufContracts(t *testing.T) {
	// 1. NodeControlService descriptors (Enroll unary + Connect bidi stream).
	nc := simulsysv1.NodeControlService_ServiceDesc
	if nc.ServiceName != "simulsys.v1.NodeControlService" {
		t.Fatalf("unexpected NodeControlService name: %s", nc.ServiceName)
	}
	if len(nc.Methods) != 1 || nc.Methods[0].MethodName != "Enroll" {
		t.Fatalf("expected 1 unary method Enroll, got %+v", nc.Methods)
	}
	if len(nc.Streams) != 1 || nc.Streams[0].StreamName != "Connect" || !nc.Streams[0].ClientStreams || !nc.Streams[0].ServerStreams {
		t.Fatalf("expected 1 bidirectional stream Connect, got %+v", nc.Streams)
	}

	// 2. ProblemPluginService descriptors (6 stateless Unary RPCs + grpc.health.v1.Health compatibility).
	pp := simulsysv1.ProblemPluginService_ServiceDesc
	if pp.ServiceName != "simulsys.v1.ProblemPluginService" {
		t.Fatalf("unexpected ProblemPluginService name: %s", pp.ServiceName)
	}
	expectedPluginMethods := map[string]bool{
		"GetManifest":        false,
		"ValidateProblem":    false,
		"EvaluateSingleShot": false,
		"Plan":               false,
		"ExecuteUnit":        false,
		"Aggregate":          false,
	}
	for _, m := range pp.Methods {
		if _, ok := expectedPluginMethods[m.MethodName]; !ok {
			t.Fatalf("unexpected ProblemPluginService method: %s", m.MethodName)
		}
		expectedPluginMethods[m.MethodName] = true
	}
	for name, seen := range expectedPluginMethods {
		if !seen {
			t.Fatalf("missing ProblemPluginService RPC: %s", name)
		}
	}
	if len(pp.Streams) != 0 {
		t.Fatalf("ProblemPluginService must be strictly unary, got streams: %+v", pp.Streams)
	}

	// Verify grpc.health.v1.Health registers cleanly alongside ProblemPluginService.
	srv := grpc.NewServer()
	healthSrv := health.NewServer()
	healthpb.RegisterHealthServer(srv, healthSrv)
	simulsysv1.RegisterProblemPluginServiceServer(srv, simulsysv1.UnimplementedProblemPluginServiceServer{})
	info := srv.GetServiceInfo()
	if _, ok := info["grpc.health.v1.Health"]; !ok {
		t.Fatal("expected grpc.health.v1.Health registered")
	}
	if _, ok := info["simulsys.v1.ProblemPluginService"]; !ok {
		t.Fatal("expected simulsys.v1.ProblemPluginService registered")
	}

	// 3. HostService descriptors (5 Unary callback RPCs).
	hs := simulsysv1.HostService_ServiceDesc
	if hs.ServiceName != "simulsys.v1.HostService" {
		t.Fatalf("unexpected HostService name: %s", hs.ServiceName)
	}
	expectedHostMethods := map[string]bool{
		"RunProcess":      false,
		"RunProcessGroup": false,
		"StageFile":       false,
		"ReportProgress":  false,
		"ExportArtifact":  false,
	}
	for _, m := range hs.Methods {
		if _, ok := expectedHostMethods[m.MethodName]; !ok {
			t.Fatalf("unexpected HostService method: %s", m.MethodName)
		}
		expectedHostMethods[m.MethodName] = true
	}
	for name, seen := range expectedHostMethods {
		if !seen {
			t.Fatalf("missing HostService RPC: %s", name)
		}
	}

	// 4. Wire round-trip check for frozen control-plane messages (including PrefetchDataset reservation).
	msgs := []proto.Message{
		&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_Hello{
				Hello: &simulsysv1.NodeHello{
					NodeId:   "01950000-0000-7000-8000-000000000001",
					NodeName: "node-a",
					TotalCapacity: &simulsysv1.PoolCapacity{
						LightweightSlots:       16,
						IsolatedSingleSlots:    2,
						IsolatedSingleMemoryMb: 2048,
						HeavyParallelCpuCores:  8,
						HeavyParallelMemoryMb:  16384,
					},
				},
			},
		},
		&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_Progress{
				Progress: &simulsysv1.WorkUnitProgress{
					LeaseId:        "lease-1",
					SeqNo:          2,
					CompletedCases: 3,
					TotalCases:     10,
					LogChunk:       []byte("running case 3\n"),
				},
			},
		},
		&simulsysv1.PanelToNodeMessage{
			Payload: &simulsysv1.PanelToNodeMessage_Prefetch{
				Prefetch: &simulsysv1.PrefetchDataset{
					DatasetDigest:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					ManifestBlobSha256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
					DataAccessToken:    "sim_data_scoped",
					DataBaseUrl:        "http://127.0.0.1:2077",
				},
			},
		},
		&simulsysv1.PanelToNodeMessage{
			Payload: &simulsysv1.PanelToNodeMessage_ValidateReq{
				ValidateReq: &simulsysv1.DispatchValidateProblem{
					ValidationRequestId: "val-1",
					PluginId:            "builtin.objective",
					PluginVersion:       "1.0.0",
					DeadlineMs:          15000,
				},
			},
		},
		&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
				ValidateResp: &simulsysv1.ValidateProblemResponse{
					ValidationRequestId: "val-1",
					Valid:               true,
				},
			},
		},
		&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_Heartbeat{
				Heartbeat: &simulsysv1.CreditAndHeartbeat{
					AvailableCredits: &simulsysv1.PoolCredits{LightweightSlots: 4},
					Telemetry: &simulsysv1.NodeTelemetry{
						SidecarHealthy:        false,
						Capabilities:          []string{"plugin:oi_coding@^1.0"},
						HasCapabilitiesUpdate: true,
						HasPluginsUpdate:      true,
					},
					TimestampUnixMs: 1700000000000,
				},
			},
		},
		&simulsysv1.PanelToNodeMessage{
			Payload: &simulsysv1.PanelToNodeMessage_Dispatch{
				Dispatch: &simulsysv1.DispatchWorkUnit{
					WorkUnitId:       "wu-1",
					EvaluationId:     "eval-1",
					SubmissionId:     "sub-1",
					LeaseId:          "lease-1",
					AttemptNo:        1,
					Kind:             simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT,
					ExecutionClass:   simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE,
					PluginId:         "plugin.oi_coding",
					PluginVersion:    "1.0.0",
					StageId:          "run",
					UnitId:           "batch-1",
					ResolvedInputs:   map[string]*simulsysv1.ArtifactRef{"bin": {Name: "main", Sha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SizeBytes: 128, Kind: simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE}},
					StageResultsJson: []byte(`{"stages":[]}`),
					ArtifactRefs:     []*simulsysv1.ArtifactRef{{Name: "main", Sha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SizeBytes: 128}},
				},
			},
		},
		&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_Completed{
				Completed: &simulsysv1.WorkUnitCompleted{
					LeaseId:           "lease-1",
					SeqNo:             1,
					WorkUnitId:        "wu-1",
					AttemptNo:         1,
					Succeeded:         true,
					UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
					ExecutionPlanJson: []byte(`{"stages":[]}`),
					NamedOutputs:      map[string]*simulsysv1.ArtifactRef{"bin": {Name: "main", Sha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SizeBytes: 128}},
					UnitMetadataJson:  []byte(`{"compiler":"g++"}`),
				},
			},
		},
		&simulsysv1.ExecuteUnitRequest{
			StageId:            "run",
			UnitId:             "batch-1",
			TaskToken:          "tok-1",
			TaskWorkDir:        "/tmp/task-1",
			ResolvedInputPaths: map[string]string{"bin": "/tmp/task-1/inputs/bin"},
		},
		&simulsysv1.AggregateRequest{
			StageResultsJson: []byte(`{"stages":[]}`),
			TaskToken:        "tok-2",
			TaskWorkDir:      "/tmp/task-2",
		},
		&simulsysv1.RunProcessRequest{
			TaskToken: "tok-1",
			Process: &simulsysv1.ProcessSpec{
				Name:            "solution",
				SandboxProfile:  "precision_sandbox",
				Argv:            []string{"./main"},
				CpuLimitMs:      1000,
				ClockLimitMs:    2000,
				MemoryLimitMb:   256,
				MaxOutputBytes:  65536,
				PidsLimit:       16,
				CopyIn:          map[string]*simulsysv1.CopyInSource{"main": {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: "fh-1"}}},
				CopyOut:         map[string]string{"out.txt": "/tmp/task-1/out.txt"},
				CopyOutMaxBytes: 1048576,
				CopyOutCached:   []string{"main.bin"},
			},
		},
		&simulsysv1.RunProcessResponse{
			Result: &simulsysv1.ProcessResult{
				Name:              "solution",
				Status:            simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitCode:          0,
				CpuTimeMs:         12,
				ClockTimeMs:       15,
				MemoryPeakKb:      4096,
				ExitOrder:         1,
				CachedFileHandles: map[string]string{"main.bin": "fh-2"},
			},
		},
	}

	for i, m := range msgs {
		b, err := proto.Marshal(m)
		if err != nil {
			t.Fatalf("marshal msg[%d]: %v", i, err)
		}
		clone := m.ProtoReflect().New().Interface()
		if err := proto.Unmarshal(b, clone); err != nil {
			t.Fatalf("unmarshal msg[%d]: %v", i, err)
		}
		if !proto.Equal(m, clone) {
			t.Fatalf("msg[%d] mismatch after round-trip", i)
		}
	}
}
