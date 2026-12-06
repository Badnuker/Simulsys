package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/sdk/go/pluginsdk"
)

type testConfig struct {
	InvalidConfig  bool   `json:"invalid_config"`
	TransientError bool   `json:"transient_error"`
	CrashOnCall    bool   `json:"crash_on_call"`
	LogSecrets     bool   `json:"log_secrets"`
	StartedFile    string `json:"started_file"`
	WaitFile       string `json:"wait_file"`
	Tag            string `json:"tag"`
}

type testPlugin struct {
	pluginsdk.BasePlugin
	pluginID string
	version  string
	host     pluginsdk.HostClient
}

func (p *testPlugin) ValidateProblem(_ context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	var cfg testConfig
	_ = json.Unmarshal(req.GetProblemConfigJson(), &cfg)
	if cfg.CrashOnCall {
		os.Exit(42)
	}
	if cfg.InvalidConfig {
		return &simulsysv1.PluginValidateProblemResponse{
			Valid: false,
			Diagnostics: []*simulsysv1.ValidationDiagnostic{
				{Path: "$.invalid_config", Code: "INVALID_CONFIG", Message: "problem config marked invalid", Severity: "error"},
			},
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  "problem config marked invalid",
			},
		}, nil
	}
	if cfg.TransientError {
		return &simulsysv1.PluginValidateProblemResponse{
			Valid: false,
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
				Category: "TRANSIENT_INFRA_ERROR",
				Message:  "simulated transient infra error",
			},
		}, nil
	}
	summary, _ := json.Marshal(map[string]any{
		"plugin_id":   p.pluginID,
		"version":     p.version,
		"pid":         os.Getpid(),
		"tag":         cfg.Tag,
		"env_allowed": os.Getenv("TEST_ALLOWLISTED_VAR"),
		"env_secret":  os.Getenv("SIMULSYS_NODE_CREDENTIAL"),
	})
	return &simulsysv1.PluginValidateProblemResponse{
		Valid:              true,
		DerivedSummaryJson: summary,
	}, nil
}

func (p *testPlugin) EvaluateSingleShot(ctx context.Context, req *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
	var cfg testConfig
	_ = json.Unmarshal(req.GetProblemConfigJson(), &cfg)

	if cfg.LogSecrets {
		fmt.Fprintln(os.Stdout, strings.Repeat("X", 6000))
		fmt.Fprintln(os.Stderr, "plugin debug token=sim_node_supersecret123 data=sim_data_tok999 Authorization: Bearer secret-jwt-xyz password=hunter2")
	}
	if cfg.CrashOnCall {
		os.Exit(42)
	}
	if cfg.InvalidConfig {
		return &simulsysv1.EvaluateSingleShotResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  "invalid problem config in EvaluateSingleShot",
			},
		}, nil
	}
	if cfg.TransientError {
		return &simulsysv1.EvaluateSingleShotResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
				Category: "TRANSIENT_INFRA_ERROR",
				Message:  "simulated transient infra error",
			},
		}, nil
	}
	if cfg.StartedFile != "" {
		_ = os.WriteFile(cfg.StartedFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
	}
	if cfg.WaitFile != "" {
		for {
			if _, err := os.Stat(cfg.WaitFile); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(15 * time.Millisecond):
			}
		}
	}

	report, _ := json.Marshal(map[string]any{
		"verdict":          "Accepted",
		"normalized_score": 1.0,
		"stages": []map[string]any{
			{
				"stage_id": "judge",
				"case_runs": []map[string]any{
					{
						"case_id":          fmt.Sprintf("%s@%s", p.pluginID, p.version),
						"verdict":          "Accepted",
						"dispatch_attempt": req.GetAttemptNo(),
						"note":             fmt.Sprintf("version=%s pid=%d attempt=%d", p.version, os.Getpid(), req.GetAttemptNo()),
					},
				},
			},
		},
	})
	return &simulsysv1.EvaluateSingleShotResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: report,
	}, nil
}

func (p *testPlugin) Plan(_ context.Context, req *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	var cfg testConfig
	_ = json.Unmarshal(req.GetProblemConfigJson(), &cfg)
	if cfg.CrashOnCall {
		os.Exit(42)
	}
	if cfg.InvalidConfig {
		return &simulsysv1.PlanResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  "invalid problem config in Plan",
			},
		}, nil
	}
	plan, _ := json.Marshal(map[string]any{
		"stages": []map[string]any{
			{
				"stage_id":    "run",
				"gate_policy": "all_units_passed",
				"units": []map[string]any{
					{
						"unit_id":         "u1",
						"execution_class": "lightweight",
						"unit_payload":    map[string]any{"version": p.version},
					},
				},
			},
		},
	})
	return &simulsysv1.PlanResponse{ExecutionPlanJson: plan}, nil
}

func (p *testPlugin) ExecuteUnit(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	var cfg testConfig
	_ = json.Unmarshal(req.GetProblemConfigJson(), &cfg)
	if cfg.CrashOnCall {
		os.Exit(42)
	}
	if cfg.StartedFile != "" {
		_ = os.WriteFile(cfg.StartedFile, []byte(strconv.Itoa(os.Getpid())), 0o600)
	}
	if cfg.WaitFile != "" {
		for {
			if _, err := os.Stat(cfg.WaitFile); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(15 * time.Millisecond):
			}
		}
	}
	unitResult, _ := json.Marshal(map[string]any{
		"case_runs": []map[string]any{
			{
				"case_id":          fmt.Sprintf("dag-%s@%s", p.pluginID, p.version),
				"verdict":          "Accepted",
				"dispatch_attempt": req.GetAttemptNo(),
				"note":             fmt.Sprintf("dag version=%s pid=%d", p.version, os.Getpid()),
			},
		},
	})
	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome:    simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson: unitResult,
	}, nil
}

func (p *testPlugin) Aggregate(_ context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	var payload struct {
		Stages []struct {
			StageID string `json:"stage_id"`
			Units   []struct {
				UnitResult json.RawMessage `json:"unit_result"`
			} `json:"units"`
		} `json:"stages"`
	}
	_ = json.Unmarshal(req.GetStageResultsJson(), &payload)

	var allCases []map[string]any
	for _, st := range payload.Stages {
		for _, u := range st.Units {
			var ur struct {
				CaseRuns []map[string]any `json:"case_runs"`
			}
			_ = json.Unmarshal(u.UnitResult, &ur)
			allCases = append(allCases, ur.CaseRuns...)
		}
	}
	if len(allCases) == 0 {
		allCases = []map[string]any{{"case_id": "agg", "verdict": "Accepted"}}
	}
	report, _ := json.Marshal(map[string]any{
		"verdict":          "Accepted",
		"normalized_score": 1.0,
		"stages": []map[string]any{
			{
				"stage_id":  "run",
				"case_runs": allCases,
			},
		},
	})
	return &simulsysv1.AggregateResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: report,
	}, nil
}

func main() {
	var (
		sleepChild          bool
		manifestPath        string
		tamperPluginID      string
		tamperVersion       string
		tamperAPIVersion    string
		grandchildPIDFile   string
		unhealthyMarkerFile string
		hangStartup         bool
	)
	fs := flag.NewFlagSet("extplugin", flag.ContinueOnError)
	fs.BoolVar(&sleepChild, "sleep-child", false, "run as a long-lived sleeping grandchild process")
	fs.StringVar(&manifestPath, "manifest", "manifest.json", "path to manifest.json")
	fs.StringVar(&tamperPluginID, "tamper-plugin-id", "", "override plugin_id returned by GetManifest")
	fs.StringVar(&tamperVersion, "tamper-version", "", "override version returned by GetManifest")
	fs.StringVar(&tamperAPIVersion, "tamper-api-version", "", "override plugin_api_version returned by GetManifest")
	fs.StringVar(&grandchildPIDFile, "grandchild-pid-file", "", "spawn a sleeping grandchild and write its PID to this file")
	fs.StringVar(&unhealthyMarkerFile, "unhealthy-marker-file", "", "mark gRPC Health NOT_SERVING while this file exists")
	fs.BoolVar(&hangStartup, "hang-startup", false, "block forever without listening to test startup timeout")

	// Extract known flags while leaving --listen-addr / --host-addr for pluginsdk.ParseConfig.
	var sdkArgs []string
	var ownArgs []string
	for i := 0; i < len(os.Args[1:]); i++ {
		arg := os.Args[1+i]
		if strings.HasPrefix(arg, "--listen-addr") || strings.HasPrefix(arg, "--host-addr") {
			sdkArgs = append(sdkArgs, arg)
			if !strings.Contains(arg, "=") && i+1 < len(os.Args[1:]) {
				i++
				sdkArgs = append(sdkArgs, os.Args[1+i])
			}
			continue
		}
		ownArgs = append(ownArgs, arg)
	}
	if err := fs.Parse(ownArgs); err != nil {
		fmt.Fprintf(os.Stderr, "parse flags: %v\n", err)
		os.Exit(2)
	}

	if sleepChild {
		time.Sleep(10 * time.Minute)
		return
	}

	if hangStartup {
		time.Sleep(10 * time.Minute)
		return
	}

	// Optionally spawn a sleeping grandchild process in the same process group / job object.
	if grandchildPIDFile != "" {
		exe, err := os.Executable()
		if err == nil {
			child := exec.Command(exe, "--sleep-child")
			if err := child.Start(); err == nil {
				_ = os.WriteFile(grandchildPIDFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
			}
		}
	}

	cfg, err := pluginsdk.ParseConfig(sdkArgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "parse sdk config: %v\n", err)
		os.Exit(2)
	}

	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		// Fallback to executable directory if CWD differs (e.g. working_dir_policy=work_dir).
		if exe, exeErr := os.Executable(); exeErr == nil {
			rawManifest, err = os.ReadFile(filepath.Join(filepath.Dir(exe), "manifest.json"))
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "read manifest: %v\n", err)
		os.Exit(2)
	}

	var m map[string]any
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		fmt.Fprintf(os.Stderr, "unmarshal manifest: %v\n", err)
		os.Exit(2)
	}
	if tamperPluginID != "" {
		m["plugin_id"] = tamperPluginID
	}
	if tamperVersion != "" {
		m["version"] = tamperVersion
	}
	if tamperAPIVersion != "" {
		m["plugin_api_version"] = tamperAPIVersion
	}
	finalManifest, _ := json.Marshal(m)
	pluginID, _ := m["plugin_id"].(string)
	version, _ := m["version"].(string)

	var hostClient pluginsdk.HostClient
	if cfg.HostAddr != "" {
		if hc, err := pluginsdk.DialHostService(cfg.HostAddr); err == nil {
			hostClient = hc
			defer hc.Close()
		}
	}

	plugin := &testPlugin{
		BasePlugin: pluginsdk.NewBasePlugin(finalManifest),
		pluginID:   pluginID,
		version:    version,
		host:       hostClient,
	}

	if unhealthyMarkerFile != "" {
		srv := pluginsdk.NewServer(cfg, plugin)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			<-srv.Ready()
			ticker := time.NewTicker(25 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					_, err := os.Stat(unhealthyMarkerFile)
					srv.SetServingStatus(err != nil)
				}
			}
		}()
		if os.Getenv(pluginsdk.EnvStdinShutdown) == "1" {
			go func() {
				buf := make([]byte, 16)
				for {
					if _, err := os.Stdin.Read(buf); err != nil {
						cancel()
						return
					}
				}
			}()
		}
		if err := srv.Serve(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "serve error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if err := pluginsdk.Run(context.Background(), cfg, plugin); err != nil {
		fmt.Fprintf(os.Stderr, "plugin run error: %v\n", err)
		os.Exit(1)
	}
}
