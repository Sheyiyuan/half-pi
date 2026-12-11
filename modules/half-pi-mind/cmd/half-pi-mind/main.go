package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/gateway-core/hub"
	"github.com/Sheyiyuan/half-pi/modules/gateway-core/protocol"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/events"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/adminipc"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/dispatcher"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/facegateway"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/setup"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/statelock"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		os.Exit(writeRunError(os.Args[1:], os.Stderr, err))
	}
}

func writeRunError(args []string, output io.Writer, err error) int {
	var cliErr *cliError
	if errors.As(err, &cliErr) {
		if isManagementCommand(args) && wantsJSONOutput(args) {
			response := struct {
				OK    bool `json:"ok"`
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}{OK: false}
			response.Error.Code = cliErr.code
			response.Error.Message = cliErr.msg
			_ = json.NewEncoder(output).Encode(response)
		} else {
			fmt.Fprintf(output, "%s: %s\n", cliErr.code, cliErr.msg)
		}
		return cliErr.exit
	}
	fmt.Fprintf(output, "Mind exited: %v\n", err)
	return 1
}

func wantsJSONOutput(args []string) bool {
	for i, arg := range args {
		if arg == "--format=json" {
			return true
		}
		if arg == "--format" && i+1 < len(args) && args[i+1] == "json" {
			return true
		}
	}
	return false
}

func run(args []string, output, logs io.Writer) (runErr error) {
	if isManagementCommand(args) {
		return runCLI(args, output, logs)
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return usage("unknown command %q", args[0])
	}
	var (
		showVersion  bool
		replMode     bool
		composeLocal bool
	)
	flags := flag.NewFlagSet("half-pi-mind", flag.ContinueOnError)
	flags.SetOutput(logs)
	flags.BoolVar(&showVersion, "version", false, "打印版本号")
	flags.BoolVar(&replMode, "repl", false, "交互式 REPL 模式")
	flags.BoolVar(&composeLocal, "compose-local", false, "启动仅由宿主回环接口发布的 Compose 演示服务")
	if err := flags.Parse(args); err != nil {
		return usage("%v", err)
	}
	if flags.NArg() > 0 {
		return usage("unknown command %q", flags.Arg(0))
	}

	if showVersion {
		_, err := fmt.Fprintln(output, "half-pi-mind version dev")
		return err
	}

	env, err := setup.Init()
	if err != nil {
		return fmt.Errorf("init: %w", err)
	}
	startedAt := time.Now().UTC()
	mode := "service"
	if replMode {
		mode = "repl"
	}
	lockCtx, cancelLock := context.WithTimeout(context.Background(), 2*time.Second)
	stateLock, err := statelock.Acquire(lockCtx, env.LockPath, statelock.Info{PID: os.Getpid(), Mode: mode, StartedAt: startedAt})
	cancelLock()
	if err != nil {
		return fmt.Errorf("acquire state lock: %w", err)
	}
	defer func() {
		if err := stateLock.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("release state lock: %w", err))
		}
	}()

	cfg, err := config.Load(env.Config)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if composeLocal {
		if err := configureComposeLocalServer(env.RunDir, &cfg.Server); err != nil {
			return err
		}
	}
	if err := management.ValidateConfig(cfg); err != nil {
		return fmt.Errorf("validate config: %w", err)
	}

	db, err := store.New(env.DBPath)
	if err != nil {
		return fmt.Errorf("initialize store: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close store: %w", err))
		}
	}()
	var vaultSvc *vault.Service
	var vaultInitErr error
	keyPath := vault.DefaultKeyPath(env.RunDir)
	allowLocalTools := requestsLocalTools(cfg, replMode)
	if allowLocalTools {
		// 持有 Mind 状态锁，离线管理无法在本机工具开启时创建保险箱。
		allowLocalTools, err = canEnableUnisolatedLocalTools(db, keyPath)
		if err != nil {
			return fmt.Errorf("check Mind-local tool isolation: %w", err)
		}
		if !allowLocalTools {
			fmt.Fprintln(logs, "warning: unisolated Mind-local tools are disabled because this Mind has a configured secret vault")
		}
	}
	cfg.Server.AllowLocalTools = &allowLocalTools
	if allowLocalTools {
		vaultInitErr = errVaultDisabledForLocalTools
	} else if v, err := vault.NewFromKeyPath(db, keyPath); err != nil {
		vaultInitErr = err
		fmt.Fprintf(logs, "warning: initialize secret vault: %v (vault operations will fail closed)\n", err)
	} else {
		vaultSvc = v
		defer vaultSvc.Close()
	}
	var faceGateway *facegateway.Gateway
	artifacts, err := artifact.New(context.Background(), db, filepath.Join(env.DataDir, "artifacts"), artifact.Options{
		MaxFileBytes: cfg.Artifacts.MaxFileBytes, MaxConversationBytes: cfg.Artifacts.MaxConversationBytes,
		MaxTotalBytes: cfg.Artifacts.MaxTotalBytes, TTL: cfg.Artifacts.DefaultTTL, GCInterval: cfg.Artifacts.GCInterval,
		OnGCError: func(err error) { fmt.Fprintf(logs, "artifact garbage collection: %v\n", err) },
		OnReady: func(ref protocol.ArtifactRef) {
			if faceGateway != nil {
				faceGateway.PublishArtifactReady(ref)
			}
		},
	})
	if err != nil {
		return fmt.Errorf("initialize artifact storage: %w", err)
	}
	defer artifacts.Close()
	if count, err := db.LegacyHandTokenCount(); err != nil {
		return fmt.Errorf("check legacy Hand credentials: %w", err)
	} else if count > 0 {
		fmt.Fprintf(logs, "warning: %d legacy Hand credentials are disabled; recreate them with /hand add\n", count)
	}
	if recovered, err := db.RecoverRemoteRuns(); err != nil {
		return fmt.Errorf("recover remote runs: %w", err)
	} else if recovered > 0 {
		fmt.Fprintf(logs, "recovered %d unfinished remote runs\n", recovered)
	}
	if recovered, err := db.RecoverRemoteTasks(); err != nil {
		return fmt.Errorf("recover remote tasks: %w", err)
	} else if recovered > 0 {
		fmt.Fprintf(logs, "marked %d unfinished remote tasks stale\n", recovered)
	}
	if recovered, err := db.RecoverApprovals(time.Now().UTC()); err != nil {
		return fmt.Errorf("recover approvals: %w", err)
	} else if recovered > 0 {
		fmt.Fprintf(logs, "cancelled %d unfinished approvals\n", recovered)
	}
	if err := db.RecoverDelegationApprovals(context.Background(), time.Now().UTC()); err != nil {
		return fmt.Errorf("recover delegation approvals: %w", err)
	}

	bus := events.NewEventBus()
	defer bus.Close()

	if !replMode {
		logPath := filepath.Join(env.LogDir, "mind.log")
		fw, err := events.NewFileWriter(logPath)
		if err != nil {
			fmt.Fprintf(logs, "log file open failed: %v\n", err)
			bus.Subscribe(events.NewConsoleWriter())
		} else {
			bus.Subscribe(fw)
		}
	}

	wsHub := hub.New()
	authority := remoteexec.NewAuthority(wsHub, remoteexec.NewRegistry(db), bus)
	configureRemoteArtifacts(authority, artifacts)
	defer func() {
		if err := authority.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close remote execution: %w", err))
		}
	}()
	taskService := remoteexec.NewTaskService(authority, db)
	approvalBroker, err := approval.New(approval.Config{Auditor: db})
	if err != nil {
		return fmt.Errorf("initialize approval broker: %w", err)
	}
	defer func() {
		if err := approvalBroker.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close approval broker: %w", err))
		}
	}()
	ruleAnalysis := cfg.Rule.Enabled && cfg.Rule.AutoAnalysis && cfg.Delegation.Enabled && cfg.Rule.ExpiresAt.After(time.Now())
	evidence := delegationEvidence{store: db, authority: authority, tasks: taskService, pilot: cfg.Delegation, rulesEnabled: ruleAnalysis}
	worker, closeWorkerLifecycle, err := configuredDelegationWorker(cfg, evidence, bus, approvalBroker)
	if err != nil {
		return err
	}
	if closeWorkerLifecycle != nil {
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := closeWorkerLifecycle(ctx); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("close delegation lifecycle: %w", err))
			}
		}()
	}
	delegationScheduler := delegation.NewScheduler(db, worker, delegationChildren{store: db, authority: authority, tasks: taskService}, evidence.eligible)
	if err := delegationScheduler.Recover(context.Background()); err != nil {
		return fmt.Errorf("recover delegations: %w", err)
	}
	unsubscribeDelegations := db.SubscribeDelegations(delegationScheduler.NotifyState)
	defer unsubscribeDelegations()
	conversations, err := newConversationManager(env, cfg, db, bus, approvalBroker, authority, taskService, artifacts, vaultSvc, replMode)
	if err != nil {
		return fmt.Errorf("initialize conversation runtime: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := conversations.Close(closeCtx); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close conversation lifecycle: %w", err))
		}
	}()
	if err := configureRule(context.Background(), db, cfg.Rule, conversations.GroupID()); err != nil {
		return fmt.Errorf("configure task report rule: %w", err)
	}
	if !ruleAnalysis {
		if err := db.DisableRuleAnalysis(context.Background()); err != nil {
			return err
		}
	}
	if err := cancelRevokedRuleWork(context.Background(), db, delegationScheduler, ruleAnalysis); err != nil {
		return err
	}
	delegationAdmission := &delegationAdmission{evidence: evidence}
	faceGateway, err = facegateway.New(facegateway.Config{
		Hub: wsHub, Store: db, Conversations: conversations, Approvals: approvalBroker,
		Authority: authority, Tasks: taskService, Artifacts: artifacts,
		Delegations: delegation.NewService(delegationAdmission), DelegationGrant: evidence.grant,
		DelegationAllowed:   delegationAdmission.allowed,
		RuleAnalysisEnabled: ruleAnalysis,
		WorkEnabled:         cfg.Delegation.WorkEnabled && worker != nil,
	})
	if err != nil {
		return fmt.Errorf("initialize Face Gateway: %w", err)
	}
	if cfg.Server.Enabled && cfg.Server.ReconcileTasks {
		reconciler := remoteexec.NewTaskReconciler(taskService, db, func(err error) {
			fmt.Fprintf(logs, "task reconciliation: %v\n", err)
		})
		authority.SetHandConnectWake(reconciler.WakeHand)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			reconciler.Run(ctx)
		}()
		defer func() {
			cancel()
			<-done
		}()
	}
	dispatcher.Install(wsHub, db, authority, faceGateway)
	managementRuntime := management.Runtime{
		PID: os.Getpid(), StartedAt: startedAt, Mode: mode, HubEnabled: cfg.Server.Enabled,
	}
	managementService := management.New(db, wsHub, managementRuntime)
	if vaultInitErr != nil {
		managementService.SetVaultError(vaultInitErr)
	} else {
		managementService.SetVault(vaultSvc)
	}
	faceGateway.SetManagementService(managementService)
	adminServer, err := adminipc.Start(env.ControlEndpoint, managementService)
	if err != nil {
		return fmt.Errorf("start management IPC: %w", err)
	}

	var hubServer *runningHubServer
	if cfg.Server.Enabled {
		tlsConfig, tlsErr := setup.ServerTLS(env.RunDir, cfg.Server.Host, cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile)
		if tlsErr != nil {
			return errors.Join(tlsErr, adminServer.Close())
		}
		hubServer, err = startHubServer(cfg.Server, wsHub, tlsConfig, hubArtifactServices{
			face: faceGateway, authenticate: authority.AuthenticateArtifactUpload,
			begin: artifacts.BeginUpload, download: artifacts.BeginDownload,
		})
		if err != nil {
			if closeErr := adminServer.Close(); closeErr != nil {
				return errors.Join(err, fmt.Errorf("close management IPC: %w", closeErr))
			}
			return err
		}
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := hubServer.shutdown(shutdownCtx); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("shutdown Hub server: %w", err))
			}
		}()
		managementRuntime.FaceURL, managementRuntime.HandURL = hubServer.faceURL, hubServer.handURL
		fmt.Fprintf(logs, "Face HTTPS listening on %s\n", hubServer.faceURL)
		fmt.Fprintf(logs, "Hand gRPC listening on %s\n", hubServer.handURL)
	}
	managementService.UpdateRuntime(managementRuntime)
	defer func() {
		if err := adminServer.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close management IPC: %w", err))
		}
	}()
	if worker != nil {
		ctx, cancel := context.WithCancelCause(context.Background())
		done := make(chan error, 1)
		go func() {
			err := delegationScheduler.Run(ctx)
			if ctx.Err() == nil {
				delegationAdmission.stop()
				fmt.Fprintf(logs, "delegation scheduler stopped: %v\n", err)
			}
			done <- err
		}()
		defer func() {
			delegationAdmission.stop()
			cancel(approval.ErrProcessInterrupted)
			if err := <-done; err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("stop delegation scheduler: %w", err))
			}
		}()
	}
	workCtx, stopWork := context.WithCancel(context.Background())
	workDone := make(chan struct{})
	go func() {
		defer close(workDone)
		runWork(workCtx, db, evidence, cfg.Delegation.WorkEnabled && worker != nil, logs)
	}()
	defer func() {
		stopWork()
		<-workDone
	}()
	if cfg.Rule.Enabled {
		stopRules := startRuleEvaluation(db, delegationScheduler, ruleAnalysis, logs)
		defer stopRules()
	}
	stopToolOutputCleanup := startToolOutputCleanup(db, logs)
	defer stopToolOutputCleanup()
	if !replMode && hubServer != nil {
		if err := writeMindReady(output, hubServer.ready(os.Getpid())); err != nil {
			return err
		}
	}

	if replMode {
		return runREPL(conversations, approvalBroker, bus, db, cfg.Server.Enabled, authority.Hub, managementService)
	} else {
		var serverErrors <-chan error
		if hubServer != nil {
			serverErrors = hubServer.errors
		}
		return runService(env, bus, serverErrors)
	}
}
