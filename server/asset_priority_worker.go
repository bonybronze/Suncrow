package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/LCUstiEcho/suncrow/agent"
	"github.com/LCUstiEcho/suncrow/db"
)

const (
	assetPriorityWorkerDelay          = 15 * time.Second
	assetPriorityWorkerTick           = 15 * time.Second
	assetPriorityWorkerBatch          = 25
	assetPriorityWorkerLease          = 5 * time.Minute
	assetPriorityHistoryPruneInterval = 24 * time.Hour
)

// runAssetPriorityRecomputeWorker drains the durable evidence-change queue.
// Recalculation only reads stored evidence; collection stays with the task
// actions that already own scope and policy checks.
func (s *Server) runAssetPriorityRecomputeWorker(ctx context.Context) {
	if as := s.assetStore(); as != nil {
		needDrain := false
		modelVersion, err := agent.ActiveAssetPriorityModelVersion(as)
		if err != nil {
			log.Printf("[asset-priority] load active model version: %v; using built-in default", err)
			modelVersion = agent.AssetPriorityModelVersion()
		}
		if queued, err := as.EnqueueAssetPriorityModelBackfill(modelVersion); err != nil {
			log.Printf("[asset-priority] model backfill enqueue: %v", err)
		} else if queued > 0 {
			log.Printf("[asset-priority] queued %d assets for model %s backfill", queued, modelVersion)
			needDrain = true
		}
		if queued, err := as.EnqueueAssetPriorityConfidenceBackfill(); err != nil {
			log.Printf("[asset-priority] confidence backfill enqueue: %v", err)
		} else if queued > 0 {
			log.Printf("[asset-priority] queued %d assets for confidence backfill", queued)
			needDrain = true
		}
		if needDrain {
			s.recomputeAssetPriorityQueue(ctx)
		}
	}
	timer := time.NewTimer(assetPriorityWorkerDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
	}
	s.recomputeAssetPriorityQueue(ctx)
	s.runAssetPriorityCalibrationOnce(ctx)
	nextCalibration := time.Now().Add(6 * time.Hour)
	nextHistoryPrune := time.Now()
	ticker := time.NewTicker(assetPriorityWorkerTick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.recomputeAssetPriorityQueue(ctx)
			if time.Now().After(nextCalibration) {
				s.runAssetPriorityCalibrationOnce(ctx)
				nextCalibration = time.Now().Add(6 * time.Hour)
			}
			if time.Now().After(nextHistoryPrune) {
				s.pruneAssetPriorityHistoryOnce(ctx)
				nextHistoryPrune = time.Now().Add(assetPriorityHistoryPruneInterval)
			}
		}
	}
}

// pruneAssetPriorityHistoryOnce bounds the append-only score history table.
// Snapshots beyond the retention window are deleted in batches; the newest
// rows per score stay available to the history API.
func (s *Server) pruneAssetPriorityHistoryOnce(ctx context.Context) {
	as := s.assetStore()
	if as == nil {
		return
	}
	retention := db.AssetEntryScoreHistoryRetentionPerScore
	pruned, err := as.PruneAssetEntryScoreHistory(ctx, retention, 5000)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[asset-priority] history retention: prune failed: %v", err)
		}
		return
	}
	stats, err := as.AssetEntryScoreHistoryStats(ctx, retention)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("[asset-priority] history retention: stats failed: %v", err)
		}
		return
	}
	log.Printf("[asset-priority] history retention: %d row(s), max %d per score (limit %d), pruned %d",
		stats.Total, stats.MaxPerScore, retention, pruned)
	if stats.ScoresOverLimit > 0 {
		log.Printf("[asset-priority] history retention warning: %d score(s) exceed %d snapshots (max %d)",
			stats.ScoresOverLimit, retention, stats.MaxPerScore)
	}
}

const assetPriorityCalibrationInterval = 7 * 24 * time.Hour

// runAssetPriorityCalibrationOnce builds a periodic assessment from the last
// 30 days of observed outcomes. The database enforces the 7-day cadence, and
// the assessment never mutates the active model by itself.
func (s *Server) runAssetPriorityCalibrationOnce(ctx context.Context) {
	as := s.assetStore()
	if as == nil {
		return
	}
	if err := ctx.Err(); err != nil {
		return
	}
	since := time.Now().UTC().AddDate(0, 0, -30)
	metrics, err := as.AssetPriorityCalibrationMetrics(nil, false, since)
	if err != nil {
		log.Printf("[asset-priority] calibration metrics: %v", err)
		return
	}
	cfg, err := agent.LoadActiveAssetPriorityModelConfig(as)
	if err != nil {
		log.Printf("[asset-priority] calibration load active model: %v", err)
		return
	}
	assessment := agent.BuildAssetPriorityCalibrationAssessment(metrics, &cfg, time.Now().UTC())
	raw, err := json.Marshal(assessment)
	if err != nil {
		log.Printf("[asset-priority] calibration marshal: %v", err)
		return
	}
	run, inserted, err := as.RecordAssetPriorityCalibrationRun(cfg.ModelVersion, assessment.Status, metrics.ActionTotal, raw, assetPriorityCalibrationInterval)
	if err != nil {
		log.Printf("[asset-priority] calibration persist: %v", err)
		return
	}
	if inserted && run != nil {
		log.Printf("[asset-priority] calibration run=%d status=%s recommendations=%d", run.RunID, run.Status, len(assessment.Recommendations))
	}
}

func (s *Server) recomputeAssetPriorityQueue(ctx context.Context) {
	as := s.assetStore()
	if as == nil {
		return
	}
	host, _ := os.Hostname()
	workerID := fmt.Sprintf("priority-%s-%d", host, os.Getpid())
	for {
		if err := ctx.Err(); err != nil {
			return
		}
		jobs, err := as.ClaimAssetScoreRecomputeJobs(workerID, assetPriorityWorkerBatch, assetPriorityWorkerLease)
		if err != nil {
			log.Printf("[asset-priority] claim: %v", err)
			return
		}
		if len(jobs) == 0 {
			return
		}
		// Score one claimed batch per trigger reason so the evidence queries,
		// model config loads and feedback reads run once for the entire batch.
		groupOrder := make([]string, 0, 2)
		groups := make(map[string][]db.AssetScoreRecomputeJob, 2)
		for _, job := range jobs {
			reason := strings.Join(job.Reasons, ",")
			if reason == "" {
				reason = "evidence_changed"
			}
			if _, ok := groups[reason]; !ok {
				groupOrder = append(groupOrder, reason)
			}
			groups[reason] = append(groups[reason], job)
		}
		for _, reason := range groupOrder {
			if err := ctx.Err(); err != nil {
				return
			}
			group := groups[reason]
			ids := make([]int64, 0, len(group))
			for _, job := range group {
				ids = append(ids, job.AssetID)
			}
			_, recomputeErr := agent.RecomputeGlobalAssetPrioritiesByIDsWithReason(ctx, as, ids, reason)
			if recomputeErr != nil {
				for _, job := range group {
					if _, err := as.FailAssetScoreRecomputeJob(job.AssetID, workerID, recomputeErr.Error()); err != nil {
						log.Printf("[asset-priority] fail asset=%d: %v", job.AssetID, err)
					}
				}
				continue
			}
			// Assets deleted or moved out of the external plane after enqueueing
			// are absent from the batch result; draining their jobs matches the
			// single-asset "not found" behavior.
			for _, job := range group {
				if _, err := as.CompleteAssetScoreRecomputeJob(job.AssetID, workerID); err != nil {
					log.Printf("[asset-priority] complete asset=%d: %v", job.AssetID, err)
				}
			}
		}
		if len(jobs) < assetPriorityWorkerBatch {
			return
		}
	}
}
