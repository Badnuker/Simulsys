package broker

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/criyle/go-judge/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/fsguard"
	"simulsys/internal/shared/uuidv7"
)

type preparedProcess struct {
	name          string
	cmd           *pb.Request_CmdType
	stdoutRelPath string
	stderrRelPath string
	copyOutRels   map[string]string // sandbox_rel_path -> task_work_dir relSlash
}

func (b *Broker) runProcess(ctx context.Context, req *simulsysv1.RunProcessRequest) (*simulsysv1.RunProcessResponse, error) {
	st, err := b.lookupActiveTask(req.GetTaskToken())
	if err != nil {
		return nil, err
	}
	if b.cfg.Sidecar == nil {
		return nil, status.Error(codes.FailedPrecondition, "tier 1 go-judge sidecar is not configured")
	}
	spec := req.GetProcess()
	if spec == nil {
		return nil, status.Error(codes.InvalidArgument, "process spec is required")
	}

	// ADR-0005 Single Source of Concurrency: at most 1 active RunProcess/RunProcessGroup per task_token.
	if !st.acquireExecSlot() {
		return nil, status.Error(codes.FailedPrecondition, "concurrent sandbox execution on the same task_token is forbidden (ADR-0005)")
	}
	defer st.releaseExecSlot()

	prep, err := b.prepareProcess(st, spec, nil, 0)
	if err != nil {
		return nil, err
	}

	callCtx, cancel := mergeContext(ctx, st.ctx)
	defer cancel()

	gjReq := pb.Request_builder{
		RequestID: uuidv7.NewAt(b.clk.Now().UTC()).String(),
		Cmd:       []*pb.Request_CmdType{prep.cmd},
	}.Build()

	execStart := time.Now()
	profile := effectiveSandboxProfile(spec.GetSandboxProfile())
	gjResp, err := b.cfg.Sidecar.Exec(callCtx, gjReq)
	execDur := time.Since(execStart)
	if err != nil {
		b.recordSandboxExec(profile, "error", execDur)
		return nil, mapSidecarError("RunProcess", err)
	}
	if gjResp.GetError() != "" {
		b.recordSandboxExec(profile, "error", execDur)
		return nil, status.Errorf(codes.Internal, "go-judge error: %s", gjResp.GetError())
	}
	results := gjResp.GetResults()
	if len(results) != 1 {
		b.recordSandboxExec(profile, "error", execDur)
		return nil, status.Errorf(codes.Internal, "go-judge returned %d results for RunProcess, expected 1", len(results))
	}

	procRes, err := b.finalizeProcessResult(st, prep, results[0])
	if err != nil {
		b.recordSandboxExec(profile, "error", execDur)
		return nil, err
	}
	b.recordSandboxExec(profile, sandboxOutcomeLabel(procRes.GetStatus()), execDur)
	return &simulsysv1.RunProcessResponse{
		Result: procRes,
	}, nil
}

const maxPipeFD = 64

func (b *Broker) runProcessGroup(ctx context.Context, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
	st, err := b.lookupActiveTask(req.GetTaskToken())
	if err != nil {
		return nil, err
	}
	if b.cfg.Sidecar == nil {
		return nil, status.Error(codes.FailedPrecondition, "tier 1 go-judge sidecar is not configured")
	}

	procs := req.GetProcesses()
	if len(procs) < 2 {
		return nil, status.Errorf(codes.InvalidArgument, "RunProcessGroup requires at least 2 processes, got %d", len(procs))
	}
	if req.GetClockLimitMs() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "RunProcessGroup requires clock_limit_ms > 0")
	}

	effectiveClockMs := req.GetClockLimitMs()
	if effectiveClockMs > b.cfg.MaxProcessGroupClockLimitMs {
		effectiveClockMs = b.cfg.MaxProcessGroupClockLimitMs
	}
	graceMs := req.GetGracePeriodMs()
	if graceMs <= 0 {
		graceMs = DefaultProcessGroupGracePeriodMs
	} else if graceMs > MaxProcessGroupGracePeriodMs {
		graceMs = MaxProcessGroupGracePeriodMs
	}

	nameToIdx := make(map[string]int, len(procs))
	for i, spec := range procs {
		if spec == nil {
			return nil, status.Errorf(codes.InvalidArgument, "process[%d] is nil", i)
		}
		name := strings.TrimSpace(spec.GetName())
		if name == "" {
			return nil, status.Errorf(codes.InvalidArgument, "process[%d] name is required", i)
		}
		if _, dup := nameToIdx[name]; dup {
			return nil, status.Errorf(codes.InvalidArgument, "duplicate process name %q", name)
		}
		nameToIdx[name] = i
	}

	pipedFDs := make([]map[int]bool, len(procs))
	for i := range pipedFDs {
		pipedFDs[i] = make(map[int]bool)
	}
	pipeMappings := make([]*pb.Request_PipeMap, 0, len(req.GetPipeMappings()))
	for i, pm := range req.GetPipeMappings() {
		if pm == nil {
			return nil, status.Errorf(codes.InvalidArgument, "pipe_mappings[%d] is nil", i)
		}
		fromName := strings.TrimSpace(pm.GetFromProcess())
		toName := strings.TrimSpace(pm.GetToProcess())
		fromIdx, okFrom := nameToIdx[fromName]
		toIdx, okTo := nameToIdx[toName]
		if !okFrom {
			return nil, status.Errorf(codes.InvalidArgument, "pipe_mappings[%d] references unknown from_process %q", i, fromName)
		}
		if !okTo {
			return nil, status.Errorf(codes.InvalidArgument, "pipe_mappings[%d] references unknown to_process %q", i, toName)
		}
		if fromIdx == toIdx {
			return nil, status.Errorf(codes.InvalidArgument, "pipe_mappings[%d] self-loop on process %q is forbidden", i, fromName)
		}
		fromFD := int(pm.GetFromFd())
		toFD := int(pm.GetToFd())
		if fromFD < 0 || fromFD > maxPipeFD || toFD < 0 || toFD > maxPipeFD {
			return nil, status.Errorf(codes.InvalidArgument, "pipe_mappings[%d] fd out of bounds (from=%d, to=%d)", i, fromFD, toFD)
		}
		if pipedFDs[fromIdx][fromFD] {
			return nil, status.Errorf(codes.InvalidArgument, "pipe_mappings[%d] duplicate fd binding on %s:%d", i, fromName, fromFD)
		}
		if pipedFDs[toIdx][toFD] {
			return nil, status.Errorf(codes.InvalidArgument, "pipe_mappings[%d] duplicate fd binding on %s:%d", i, toName, toFD)
		}
		pipedFDs[fromIdx][fromFD] = true
		pipedFDs[toIdx][toFD] = true

		// go-judge convention: PipeMap.In writes into the pipe (from_process:from_fd),
		// PipeMap.Out reads out of the pipe (to_process:to_fd).
		pipeMappings = append(pipeMappings, pb.Request_PipeMap_builder{
			In: pb.Request_PipeMap_PipeIndex_builder{
				Index: int32(fromIdx),
				Fd:    int32(fromFD),
			}.Build(),
			Out: pb.Request_PipeMap_PipeIndex_builder{
				Index: int32(toIdx),
				Fd:    int32(toFD),
			}.Build(),
		}.Build())
	}

	// ADR-0005 Single Source of Concurrency: at most 1 active RunProcess/RunProcessGroup per task_token.
	if !st.acquireExecSlot() {
		return nil, status.Error(codes.FailedPrecondition, "concurrent sandbox execution on the same task_token is forbidden (ADR-0005)")
	}
	defer st.releaseExecSlot()

	preps := make([]preparedProcess, len(procs))
	cmds := make([]*pb.Request_CmdType, len(procs))
	for i, spec := range procs {
		prep, err := b.prepareProcess(st, spec, pipedFDs[i], effectiveClockMs)
		if err != nil {
			return nil, err
		}
		preps[i] = prep
		cmds[i] = prep.cmd
	}

	mergedCtx, cancelMerged := mergeContext(ctx, st.ctx)
	defer cancelMerged()

	callCtx, cancelTimeout := context.WithTimeout(mergedCtx, time.Duration(effectiveClockMs+graceMs+1000)*time.Millisecond)
	defer cancelTimeout()

	// NOTE (best-effort only): the real go-judge sidecar ignores these custom gRPC
	// metadata keys, so grace_period_ms and SIMULSYS_PIPE_PROXY_CPU are validated and
	// clamped here but are NOT enforced by the real sidecar yet (only the fake sidecar
	// used in tests observes them). Hard limits remain enforced by go-judge itself:
	// the per-process clock_limit and cgroup.kill cleanup. The overall RPC deadline
	// (clock limit + grace + 1s) is enforced locally via callCtx above.
	mdPairs := []string{"x-simulsys-grace-period-ms", strconv.FormatInt(graceMs, 10)}
	if b.cfg.PipeProxyCPU != "" {
		mdPairs = append(mdPairs, "x-simulsys-pipe-proxy-cpu", b.cfg.PipeProxyCPU)
	}
	callCtx = metadata.AppendToOutgoingContext(callCtx, mdPairs...)

	gjReq := pb.Request_builder{
		RequestID:   uuidv7.NewAt(b.clk.Now().UTC()).String(),
		Cmd:         cmds,
		PipeMapping: pipeMappings,
	}.Build()

	execStart := time.Now()
	groupProfile := effectiveSandboxProfile(procs[0].GetSandboxProfile())
	gjResp, err := b.cfg.Sidecar.Exec(callCtx, gjReq)
	execDur := time.Since(execStart)
	if err != nil {
		b.recordSandboxExec(groupProfile, "error", execDur)
		return nil, mapSidecarError("RunProcessGroup", err)
	}
	if gjResp.GetError() != "" {
		b.recordSandboxExec(groupProfile, "error", execDur)
		return nil, status.Errorf(codes.Internal, "go-judge error: %s", gjResp.GetError())
	}
	rawResults := gjResp.GetResults()
	if len(rawResults) != len(procs) {
		b.recordSandboxExec(groupProfile, "error", execDur)
		return nil, status.Errorf(codes.Internal, "go-judge returned %d results for RunProcessGroup, expected %d", len(rawResults), len(procs))
	}

	outResults := make([]*simulsysv1.ProcessResult, len(procs))
	for i, raw := range rawResults {
		procRes, err := b.finalizeProcessResult(st, preps[i], raw)
		if err != nil {
			b.recordSandboxExec(effectiveSandboxProfile(procs[i].GetSandboxProfile()), "error", execDur)
			return nil, err
		}
		b.recordSandboxExec(effectiveSandboxProfile(procs[i].GetSandboxProfile()), sandboxOutcomeLabel(procRes.GetStatus()), execDur)
		outResults[i] = procRes
	}
	return &simulsysv1.RunProcessGroupResponse{
		Results: outResults,
	}, nil
}

func (b *Broker) prepareProcess(
	st *taskState,
	spec *simulsysv1.ProcessSpec,
	pipedFDs map[int]bool,
	groupClockLimitMs int64,
) (preparedProcess, error) {
	if len(spec.GetArgv()) == 0 {
		return preparedProcess{}, status.Error(codes.InvalidArgument, "process argv must not be empty")
	}
	if spec.GetCpuLimitMs() < 0 || spec.GetClockLimitMs() < 0 || spec.GetMemoryLimitMb() < 0 ||
		spec.GetPidsLimit() < 0 || spec.GetMaxOutputBytes() < 0 || spec.GetCopyOutMaxBytes() < 0 {
		return preparedProcess{}, status.Error(codes.InvalidArgument, "resource limits must be non-negative")
	}

	// Tier 2 (custom toolchain images / non-precision profiles) is contract-only until Slice 5.
	if p := strings.TrimSpace(spec.GetSandboxProfile()); p != "" && p != "precision_sandbox" {
		return preparedProcess{}, status.Errorf(codes.InvalidArgument, "unsupported sandbox_profile %q (only precision_sandbox is supported on Tier 1)", p)
	}
	if strings.TrimSpace(spec.GetToolchainImage()) != "" {
		return preparedProcess{}, status.Error(codes.InvalidArgument, "toolchain_image is not supported on Tier 1 (Tier 2 arrives in a later slice)")
	}

	// 1. Validate & build Files array (fd 0=stdin, fd 1=stdout, fd 2=stderr, plus any higher piped FDs).
	maxOutput := spec.GetMaxOutputBytes()
	if maxOutput == 0 {
		maxOutput = DefaultMaxOutputBytes
	}

	fdCount := 3
	for fd := range pipedFDs {
		if fd+1 > fdCount {
			fdCount = fd + 1
		}
	}
	files := make([]*pb.Request_File, fdCount)

	// fd 0: stdin
	if pipedFDs[0] {
		if strings.TrimSpace(spec.GetStdinPath()) != "" {
			return preparedProcess{}, status.Errorf(codes.InvalidArgument, "process %q cannot specify both stdin_path and pipe mapping on fd 0", spec.GetName())
		}
		files[0] = pb.Request_File_builder{}.Build()
	} else if strings.TrimSpace(spec.GetStdinPath()) != "" {
		resolved, err := st.guard.ResolveReadFile(spec.GetStdinPath())
		if err != nil {
			return preparedProcess{}, mapPathError(err)
		}
		data, err := fsguard.ReadBoundedRegularFile(resolved, b.cfg.MaxStageFileBytes)
		if err != nil {
			return preparedProcess{}, mapPathError(err)
		}
		files[0] = pb.Request_File_builder{
			Memory: pb.Request_MemoryFile_builder{Content: data}.Build(),
		}.Build()
	} else {
		files[0] = pb.Request_File_builder{
			Memory: pb.Request_MemoryFile_builder{Content: nil}.Build(),
		}.Build()
	}

	// fd 1: stdout
	var stdoutRel string
	if pipedFDs[1] {
		if strings.TrimSpace(spec.GetStdoutPath()) != "" {
			return preparedProcess{}, status.Errorf(codes.InvalidArgument, "process %q cannot specify both stdout_path and pipe mapping on fd 1", spec.GetName())
		}
		files[1] = pb.Request_File_builder{}.Build()
	} else {
		if strings.TrimSpace(spec.GetStdoutPath()) != "" {
			_, rel, err := st.guard.ResolveWriteFile(spec.GetStdoutPath())
			if err != nil {
				return preparedProcess{}, mapPathError(err)
			}
			stdoutRel = rel
		}
		files[1] = pb.Request_File_builder{
			Pipe: pb.Request_PipeCollector_builder{
				Name: "stdout",
				Max:  maxOutput,
			}.Build(),
		}.Build()
	}

	// fd 2: stderr
	var stderrRel string
	if pipedFDs[2] {
		if strings.TrimSpace(spec.GetStderrPath()) != "" {
			return preparedProcess{}, status.Errorf(codes.InvalidArgument, "process %q cannot specify both stderr_path and pipe mapping on fd 2", spec.GetName())
		}
		files[2] = pb.Request_File_builder{}.Build()
	} else {
		if strings.TrimSpace(spec.GetStderrPath()) != "" {
			_, rel, err := st.guard.ResolveWriteFile(spec.GetStderrPath())
			if err != nil {
				return preparedProcess{}, mapPathError(err)
			}
			stderrRel = rel
		}
		files[2] = pb.Request_File_builder{
			Pipe: pb.Request_PipeCollector_builder{
				Name: "stderr",
				Max:  maxOutput,
			}.Build(),
		}.Build()
	}

	// Higher piped FDs (> 2) must be explicit empty placeholders.
	for fd := 3; fd < fdCount; fd++ {
		files[fd] = pb.Request_File_builder{}.Build()
	}

	// 2. Validate & build copy_in (both file_handles shorthand and rich CopyInSource).
	copyIn := make(map[string]*pb.Request_File, len(spec.GetFileHandles())+len(spec.GetCopyIn()))
	for _, dst := range slices.Sorted(maps.Keys(spec.GetFileHandles())) {
		cleanDst, err := fsguard.ValidateRelPath(dst, false)
		if err != nil {
			return preparedProcess{}, mapPathError(err)
		}
		handle := spec.GetFileHandles()[dst]
		remoteID, ok := st.lookupHandle(handle)
		if !ok {
			return preparedProcess{}, status.Errorf(codes.PermissionDenied, "file_handle %q does not belong to this task_token", handle)
		}
		copyIn[cleanDst] = pb.Request_File_builder{
			Cached: pb.Request_CachedFile_builder{FileID: remoteID}.Build(),
		}.Build()
	}
	for _, dst := range slices.Sorted(maps.Keys(spec.GetCopyIn())) {
		cleanDst, err := fsguard.ValidateRelPath(dst, false)
		if err != nil {
			return preparedProcess{}, mapPathError(err)
		}
		src := spec.GetCopyIn()[dst]
		if src == nil {
			return preparedProcess{}, status.Errorf(codes.InvalidArgument, "copy_in[%q] source is nil", dst)
		}
		switch s := src.Source.(type) {
		case *simulsysv1.CopyInSource_HostPath:
			resolved, err := st.guard.ResolveReadFile(s.HostPath)
			if err != nil {
				return preparedProcess{}, mapPathError(err)
			}
			data, err := fsguard.ReadBoundedRegularFile(resolved, b.cfg.MaxStageFileBytes)
			if err != nil {
				return preparedProcess{}, mapPathError(err)
			}
			copyIn[cleanDst] = pb.Request_File_builder{
				Memory: pb.Request_MemoryFile_builder{Content: data}.Build(),
			}.Build()
		case *simulsysv1.CopyInSource_FileHandle:
			remoteID, ok := st.lookupHandle(s.FileHandle)
			if !ok {
				return preparedProcess{}, status.Errorf(codes.PermissionDenied, "file_handle %q does not belong to this task_token", s.FileHandle)
			}
			copyIn[cleanDst] = pb.Request_File_builder{
				Cached: pb.Request_CachedFile_builder{FileID: remoteID}.Build(),
			}.Build()
		case *simulsysv1.CopyInSource_Content:
			copyIn[cleanDst] = pb.Request_File_builder{
				Memory: pb.Request_MemoryFile_builder{Content: s.Content}.Build(),
			}.Build()
		default:
			return preparedProcess{}, status.Errorf(codes.InvalidArgument, "copy_in[%q] has unsupported or empty source", dst)
		}
	}

	// 3. Validate & build copy_out (strictly writable inside task_work_dir).
	copyOutRels := make(map[string]string, len(spec.GetCopyOut()))
	copyOutList := make([]*pb.Request_CmdCopyOutFile, 0, len(spec.GetCopyOut()))
	for _, sandboxName := range slices.Sorted(maps.Keys(spec.GetCopyOut())) {
		cleanName, err := fsguard.ValidateRelPath(sandboxName, false)
		if err != nil {
			return preparedProcess{}, mapPathError(err)
		}
		hostDest := spec.GetCopyOut()[sandboxName]
		_, rel, err := st.guard.ResolveWriteFile(hostDest)
		if err != nil {
			return preparedProcess{}, mapPathError(err)
		}
		copyOutRels[cleanName] = rel
		copyOutList = append(copyOutList, pb.Request_CmdCopyOutFile_builder{
			Name:     cleanName,
			Optional: true,
		}.Build())
	}

	// 4. Validate & build copy_out_cached.
	copyOutCached := make([]*pb.Request_CmdCopyOutFile, 0, len(spec.GetCopyOutCached()))
	for _, sandboxName := range spec.GetCopyOutCached() {
		cleanName, err := fsguard.ValidateRelPath(sandboxName, false)
		if err != nil {
			return preparedProcess{}, mapPathError(err)
		}
		copyOutCached = append(copyOutCached, pb.Request_CmdCopyOutFile_builder{
			Name:     cleanName,
			Optional: true,
		}.Build())
	}

	// 5. Build deterministic sorted Env list.
	envList := make([]string, 0, len(spec.GetEnv()))
	for _, k := range slices.Sorted(maps.Keys(spec.GetEnv())) {
		envList = append(envList, k+"="+spec.GetEnv()[k])
	}

	// 6. Map resource limits (ADR-0004: cgroup v2 physical memory, disable RLIMIT_AS unless explicit).
	pidsLimit := spec.GetPidsLimit()
	if pidsLimit == 0 {
		pidsLimit = DefaultPidsLimit
	}
	copyOutMax := spec.GetCopyOutMaxBytes()
	if copyOutMax == 0 {
		copyOutMax = DefaultCopyOutMaxBytes
	}
	clockMs := spec.GetClockLimitMs()
	if groupClockLimitMs > 0 && (clockMs == 0 || clockMs > groupClockLimitMs) {
		clockMs = groupClockLimitMs
	}

	cmdBuilder := pb.Request_CmdType_builder{
		Args:              append([]string(nil), spec.GetArgv()...),
		Env:               envList,
		Files:             files,
		CpuTimeLimit:      uint64(spec.GetCpuLimitMs()) * 1_000_000,
		ClockTimeLimit:    uint64(clockMs) * 1_000_000,
		MemoryLimit:       uint64(spec.GetMemoryLimitMb()) * 1024 * 1024,
		ProcLimit:         uint64(pidsLimit),
		AddressSpaceLimit: spec.GetStrictAddressSpaceLimit(),
		CpuSetLimit:       st.reg.CPUSet,
		CopyIn:            copyIn,
		CopyOut:           copyOutList,
		CopyOutCached:     copyOutCached,
		CopyOutMax:        uint64(copyOutMax),
	}

	return preparedProcess{
		name:          spec.GetName(),
		cmd:           cmdBuilder.Build(),
		stdoutRelPath: stdoutRel,
		stderrRelPath: stderrRel,
		copyOutRels:   copyOutRels,
	}, nil
}

func (b *Broker) finalizeProcessResult(st *taskState, prep preparedProcess, raw *pb.Response_Result) (*simulsysv1.ProcessResult, error) {
	// Register any copy_out_cached remote file IDs under this task_token; immediately delete if task closed!
	cachedHandles := make(map[string]string, len(raw.GetFileIDs()))
	var orphanRemoteIDs []string
	for _, name := range slices.Sorted(maps.Keys(raw.GetFileIDs())) {
		remoteID := raw.GetFileIDs()[name]
		if remoteID == "" {
			continue
		}
		handle, ok := b.registerHandle(st, remoteID)
		if !ok {
			orphanRemoteIDs = append(orphanRemoteIDs, remoteID)
			continue
		}
		cachedHandles[name] = handle
	}
	if len(orphanRemoteIDs) > 0 {
		b.deleteRemoteFiles(orphanRemoteIDs)
		return nil, status.Error(codes.Unauthenticated, "task_token expired or canceled while finalizing cached handles")
	}

	// Write stdout / stderr / copy_out outputs safely inside task_work_dir.
	outFiles := raw.GetFiles()
	if prep.stdoutRelPath != "" {
		if data, ok := outFiles["stdout"]; ok {
			if err := st.guard.WriteConfinedFile(prep.stdoutRelPath, data); err != nil {
				return nil, status.Errorf(codes.Internal, "write stdout_path: %v", err)
			}
		}
	}
	if prep.stderrRelPath != "" {
		if data, ok := outFiles["stderr"]; ok {
			if err := st.guard.WriteConfinedFile(prep.stderrRelPath, data); err != nil {
				return nil, status.Errorf(codes.Internal, "write stderr_path: %v", err)
			}
		}
	}
	for _, sandboxName := range slices.Sorted(maps.Keys(prep.copyOutRels)) {
		if data, ok := outFiles[sandboxName]; ok {
			if err := st.guard.WriteConfinedFile(prep.copyOutRels[sandboxName], data); err != nil {
				return nil, status.Errorf(codes.Internal, "write copy_out %q: %v", sandboxName, err)
			}
		}
	}

	return normalizeProcessResult(prep.name, raw, cachedHandles), nil
}

func normalizeProcessResult(name string, raw *pb.Response_Result, cachedHandles map[string]string) *simulsysv1.ProcessResult {
	var (
		ole       bool
		oomKilled bool
		exitCode  int32
		sig       int32
		errMsg    = raw.GetError()
	)

	for _, fe := range raw.GetFileError() {
		if fe.GetType() == pb.Response_FileError_CollectSizeExceeded || fe.GetType() == pb.Response_FileError_CopyOutSizeExceeded {
			ole = true
		}
		if errMsg == "" && fe.GetMessage() != "" {
			errMsg = fmt.Sprintf("%s: %s", fe.GetName(), fe.GetMessage())
		}
	}

	var normStatus simulsysv1.ProcessStatus
	switch raw.GetStatus() {
	case pb.Response_Result_Accepted:
		if ole {
			normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED
		} else {
			normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_OK
			exitCode = raw.GetExitStatus()
		}
	case pb.Response_Result_TimeLimitExceeded:
		normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED
	case pb.Response_Result_MemoryLimitExceeded:
		normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED
		oomKilled = true
	case pb.Response_Result_OutputLimitExceeded:
		normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED
		ole = true
	case pb.Response_Result_FileError:
		if ole {
			normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED
		} else {
			normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_RUNTIME_ERROR
		}
	case pb.Response_Result_NonZeroExitStatus:
		normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT
		exitCode = raw.GetExitStatus()
	case pb.Response_Result_Signalled:
		normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED
		sig = raw.GetExitStatus()
	case pb.Response_Result_DangerousSyscall:
		normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_DANGEROUS_SYSCALL
	default:
		normStatus = simulsysv1.ProcessStatus_PROCESS_STATUS_INTERNAL_ERROR
	}

	return &simulsysv1.ProcessResult{
		Name:              name,
		Status:            normStatus,
		ExitCode:          exitCode,
		Signal:            sig,
		OomKilled:         oomKilled,
		Ole:               ole,
		CpuTimeMs:         int64(raw.GetTime() / 1_000_000),
		ClockTimeMs:       int64(raw.GetRunTime() / 1_000_000),
		MemoryPeakKb:      int64(raw.GetMemory() / 1024),
		ExitOrder:         raw.GetExitOrder(),
		CachedFileHandles: cachedHandles,
		ErrorMessage:      errMsg,
	}
}

func (b *Broker) recordSandboxExec(profile, outcome string, duration time.Duration) {
	if b.cfg.OnSandboxExec != nil {
		b.cfg.OnSandboxExec(profile, outcome, duration)
	}
}

func effectiveSandboxProfile(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "precision_sandbox"
	}
	return p
}

func sandboxOutcomeLabel(st simulsysv1.ProcessStatus) string {
	switch st {
	case simulsysv1.ProcessStatus_PROCESS_STATUS_OK:
		return "ok"
	case simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED:
		return "tle"
	case simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED:
		return "mle"
	case simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED:
		return "ole"
	case simulsysv1.ProcessStatus_PROCESS_STATUS_RUNTIME_ERROR:
		return "runtime_error"
	case simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT:
		return "nonzero_exit"
	case simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED:
		return "signaled"
	case simulsysv1.ProcessStatus_PROCESS_STATUS_DANGEROUS_SYSCALL:
		return "dangerous_syscall"
	default:
		return "internal_error"
	}
}
