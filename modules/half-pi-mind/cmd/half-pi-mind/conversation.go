package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-core/events"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/approval"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/artifact"
	compactpkg "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/compact"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/conversation"
	mindlifecycle "github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/lifecycle"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/llm"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/modelregistry"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/remoteexec"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/setup"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/skill"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

func newConversationManager(env *setup.Env, cfg *config.Config, db *store.Store, bus *events.EventBus, approvals *approval.Broker, authority *remoteexec.Authority, tasks *remoteexec.TaskService, artifacts *artifact.Service, vaultSvc *vault.Service, replMode bool) (*conversation.Manager, error) {
	models := modelregistry.New(db)
	ctx := context.Background()
	if err := models.Seed(ctx, cfg.LLM); err != nil {
		return nil, fmt.Errorf("initialize model catalog: %w", err)
	}
	defaultModel, err := models.Default(ctx)
	var missingKey *modelregistry.MissingAPIKeyError
	if err != nil && !(cfg.Server.Enabled && (errors.Is(err, sql.ErrNoRows) || errors.As(err, &missingKey))) {
		return nil, fmt.Errorf("resolve default model: %w", err)
	}
	model := &config.ResolvedModel{
		ID: defaultModel.ID, Provider: defaultModel.Provider,
		ContextWindow: defaultModel.ContextWindow, MaxTokens: defaultModel.MaxTokens,
	}
	if model.ID == "" {
		model.ID, model.Provider = "unconfigured", "unconfigured"
	}
	var legacyTarget *mindlifecycle.ResolvedReviewTarget
	if cfg.Security.Review.Enabled {
		reviewModelID := cfg.Security.Review.Model
		if reviewModelID == "" {
			return nil, fmt.Errorf("security.review.model is required when review is enabled")
		}
		reviewModel, resolveErr := cfg.ResolveModel(reviewModelID)
		if resolveErr != nil {
			return nil, fmt.Errorf("resolve security review model: %w", resolveErr)
		}
		if configuredProvider := cfg.Security.Review.Provider; configuredProvider != "" && configuredProvider != reviewModel.Provider {
			return nil, fmt.Errorf("security.review provider %q does not own model %q", configuredProvider, reviewModelID)
		}
		var reviewProvider llm.Provider
		if reviewModel.Adapter == "scripted" {
			reviewProvider, err = llm.NewScriptedProviderFromFile(reviewModel.ScriptPath)
		} else {
			reviewProvider, err = llm.New(reviewModel.Adapter, reviewModel.Endpoint, reviewModel.APIKey, reviewModel.Name)
		}
		if err != nil {
			return nil, fmt.Errorf("create security review provider: %w", err)
		}
		legacyTarget = &mindlifecycle.ResolvedReviewTarget{
			Provider: reviewProvider, ProviderID: reviewModel.Provider, ModelID: reviewModel.ID,
		}
	}
	reviewer, err := newWorkspaceReviewer(cfg.Security.Review, db, models, legacyTarget)
	if err != nil {
		return nil, fmt.Errorf("create workspace reviewer: %w", err)
	}
	skills, err := skill.LoadFromDir(env.SkillsDir)
	if err != nil {
		return nil, fmt.Errorf("load skills: %w", err)
	}
	publishSkillWarnings(bus, skills)
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("get working directory: %w", err)
	}
	group, err := db.UpsertGroup(cwd)
	if err != nil {
		return nil, fmt.Errorf("initialize conversation group: %w", err)
	}
	allowLocalTools := replMode
	if cfg.Server.AllowLocalTools != nil {
		allowLocalTools = *cfg.Server.AllowLocalTools
	}
	manager, err := conversation.NewManager(conversation.Config{
		GroupID: group.ID, Models: models, ProviderID: model.Provider, ModelID: model.ID,
		Reviewer: reviewer, Store: db, Bus: bus,
		Skills: skills, SoulPath: env.SoulPath, Approvals: approvals, Authority: authority, Tasks: tasks,
		Artifacts:       artifacts,
		Vault:           vaultSvc,
		MaxToolSteps:    cfg.Server.MaxToolSteps,
		AllowLocalTools: allowLocalTools, REPLMode: replMode, EnableWebTools: cfg.Server.EnableWebTools,
		DisableToolOutputCapture: cfg.Server.DisableToolOutputCapture, DisableReportContext: cfg.Server.DisableReportContext,
	})
	if err != nil {
		return nil, err
	}
	var summaryModel *config.ResolvedModel
	var summaryProvider llm.Provider
	if cfg.Compact.Enabled {
		summaryModel, err = cfg.ResolveModel(cfg.Compact.Model)
		if err != nil {
			return nil, fmt.Errorf("resolve Compact summary model: %w", err)
		}
		if cfg.Compact.Provider != summaryModel.Provider {
			return nil, fmt.Errorf("Compact provider %q does not own model %q", cfg.Compact.Provider, cfg.Compact.Model)
		}
		if summaryModel.Adapter == "scripted" {
			summaryProvider, err = llm.NewScriptedProviderFromFile(summaryModel.ScriptPath)
		} else {
			summaryProvider, err = llm.New(summaryModel.Adapter, summaryModel.Endpoint, summaryModel.APIKey, summaryModel.Name)
		}
		if err != nil {
			return nil, fmt.Errorf("create Compact summary provider: %w", err)
		}
	}
	runtime, err := compactpkg.ResolveDynamicRuntimeConfig(cfg.Compact, model, summaryModel)
	if err != nil {
		return nil, fmt.Errorf("resolve Compact runtime: %w", err)
	}
	compactor, err := compactpkg.New(runtime, summaryProvider, db, manager, tasks)
	if err != nil {
		return nil, fmt.Errorf("create Compact engine: %w", err)
	}
	manager.SetCompactor(compactor, runtime)
	return manager, nil
}

func newWorkspaceReviewer(cfg config.SecurityReviewConfig, db *store.Store, models *modelregistry.Registry, legacyTarget *mindlifecycle.ResolvedReviewTarget) (*mindlifecycle.DynamicAIReviewer, error) {
	reviewerConfig := mindlifecycle.ReviewerConfig{PolicyVersion: cfg.PolicyVersion, Profile: cfg.Profile}
	if cfg.Enabled {
		reviewerConfig.Timeout = time.Duration(cfg.TimeoutMS) * time.Millisecond
		reviewerConfig.MaxTokens = cfg.MaxTokens
	}
	return mindlifecycle.NewDynamicAIReviewer(func(ctx context.Context, request mindlifecycle.ReviewRequest) (mindlifecycle.ResolvedReviewTarget, error) {
		modelID, err := db.GetWorkspaceReviewModelID(ctx)
		if err != nil {
			return mindlifecycle.ResolvedReviewTarget{}, err
		}
		var resolved modelregistry.Resolved
		switch {
		case modelID != "":
			resolved, err = models.ResolveModel(ctx, modelID)
		case legacyTarget != nil:
			return *legacyTarget, nil
		case request.ConversationID != "":
			resolved, err = models.Resolve(ctx, request.ConversationID, true)
		default:
			resolved, err = models.ResolveModel(ctx, "")
		}
		return mindlifecycle.ResolvedReviewTarget{
			Provider: resolved.Provider, ProviderID: resolved.Model.Provider, ModelID: resolved.Model.ID,
		}, err
	}, reviewerConfig)
}

// publishSkillWarnings 把技能加载中跳过的文件和重名冲突暴露到事件总线，
// 避免技能静默消失后用户无从排查。
func publishSkillWarnings(bus *events.EventBus, skills *skill.Store) {
	if bus == nil || skills == nil {
		return
	}
	for _, warning := range skills.Warnings() {
		bus.PublishSync(events.New("", "mind", events.LevelWarn, events.TypeSystem, "skill: "+warning))
	}
}
