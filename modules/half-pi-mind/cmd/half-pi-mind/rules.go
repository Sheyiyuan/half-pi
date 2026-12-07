package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/config"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/delegation"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/reports"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/rules"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/store"
)

func configureRule(ctx context.Context, db *store.Store, cfg config.RuleConfig, group string) error {
	now := time.Now()
	if !cfg.Enabled || !cfg.ExpiresAt.IsZero() && !cfg.ExpiresAt.After(now) {
		return db.DisableRule(ctx, now)
	}
	return db.ConfigureRule(ctx, rules.Rule{ID: cfg.ID, Revision: cfg.Revision, ExpiresAt: cfg.ExpiresAt,
		ConversationID: cfg.ConversationID, GroupID: group, HandID: cfg.HandID, PrincipalID: cfg.PrincipalID,
		TaskIDs: cfg.TaskIDs}, now)
}

func startRuleEvaluation(db *store.Store, scheduler *delegation.Scheduler, analysis bool, logs io.Writer) func() {
	ctx, cancel := context.WithCancel(context.Background())
	wake, done := make(chan struct{}, 1), make(chan struct{})
	unsubscribe := db.SubscribeConversationReports(func(report reports.Report) {
		if report.SubjectKind == reports.SubjectTask && report.ReportKind == reports.KindTaskTerminal {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
	go func() {
		defer close(done)
		rules.RunEvaluator(ctx, ruleEvaluation{db: db, scheduler: scheduler, analysis: analysis}, wake, func(err error) {
			fmt.Fprintf(logs, "rule evaluation: %v\n", err)
		})
	}()
	return func() {
		unsubscribe()
		cancel()
		<-done
	}
}

type ruleEvaluation struct {
	db        *store.Store
	scheduler *delegation.Scheduler
	analysis  bool
}

func (e ruleEvaluation) EvaluateRule(ctx context.Context, now time.Time, limit int) (int, error) {
	reports, reportErr := e.db.EvaluateRule(ctx, now, limit)
	if !e.analysis {
		return reports, reportErr
	}
	cancelErr := cancelRevokedRuleWork(ctx, e.db, e.scheduler, true)
	analysis, analysisErr := e.db.EvaluateRuleAnalysis(ctx, now, limit)
	return max(reports, analysis), errors.Join(reportErr, cancelErr, analysisErr)
}

func cancelRevokedRuleWork(ctx context.Context, db *store.Store, scheduler *delegation.Scheduler, enabled bool) error {
	revoked, err := db.ListRevokedRuleDelegations(ctx, time.Now(), enabled)
	if err != nil {
		return err
	}
	for _, record := range revoked {
		if _, err := scheduler.Cancel(ctx, record.Parent.ConversationID, record.ID); err != nil {
			return fmt.Errorf("cancel revoked rule work: %w", err)
		}
	}
	return nil
}
