package broker_test

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/broker"
)

func TestHostService_RunProcess_RejectsTier2SandboxProfileAndToolchainImage(t *testing.T) {
	b, client, _ := startTestBroker(t, nil)
	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-tier",
		LeaseID:     "lease-tier",
		DatasetDir:  t.TempDir(),
		TaskWorkDir: t.TempDir(),
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask: %v", err)
	}
	defer b.UnregisterTask("tok-tier")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cases := []struct {
		name string
		spec *simulsysv1.ProcessSpec
	}{
		{"unknown sandbox profile", &simulsysv1.ProcessSpec{Name: "p", Argv: []string{"/bin/true"}, SandboxProfile: "custom_vm"}},
		{"toolchain image", &simulsysv1.ProcessSpec{Name: "p", Argv: []string{"/bin/true"}, ToolchainImage: "gcc:13"}},
	}
	for _, tc := range cases {
		_, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{TaskToken: "tok-tier", Process: tc.spec})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("%s: expected InvalidArgument, got %v", tc.name, err)
		}
	}

	ok := &simulsysv1.ProcessSpec{Name: "p", Argv: []string{"/bin/true"}, SandboxProfile: "precision_sandbox"}
	if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{TaskToken: "tok-tier", Process: ok}); status.Code(err) == codes.InvalidArgument {
		t.Fatalf("precision_sandbox must be accepted, got %v", err)
	}
}
