package server

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/competition"
	"github.com/Autumn-27/artex/db"
)

// registerCompetitionRoutes keeps competition state under ARTEX's existing
// data directory. The routes are mounted on the normal /api mux, so the existing
// JWT and optional Basic Auth protections remain in force.
func (s *Server) registerCompetitionRoutes(mux *http.ServeMux) {
	if s.competitionService == nil {
		mux.HandleFunc("/api/competition/", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "competition service unavailable", http.StatusServiceUnavailable)
		})
		return
	}
	competition.RegisterRoutesWithHooks(mux, s.competitionService, competition.RouteHooks{
		LeaseCreated:   s.admitCompetitionLease,
		LeaseCompleted: s.recordCompetitionLeaseCompletion,
	})
}

func (s *Server) competitionTaskForWork(matchID, workID string) *Task {
	for _, task := range s.m.List() {
		if task.Mode == "competition" && task.CompetitionMatchID == matchID && task.CompetitionWorkID == workID {
			return task
		}
	}
	return nil
}

func (s *Server) competitionTaskEligible(task *Task) bool {
	if task == nil || task.Mode != "competition" {
		return true
	}
	if s.competitionService == nil {
		return false
	}
	leaseID := task.lifecycleSnapshot().CompetitionLeaseID
	return s.competitionService.ActiveLease(task.CompetitionMatchID, leaseID, task.CompetitionWorkID)
}

// admitCompetitionLease opens ARTEX's existing admission gate only after the
// weighted scheduler has reserved both global and target credits.
func (s *Server) admitCompetitionLease(matchID string, lease competition.Lease) error {
	task := s.competitionTaskForWork(matchID, lease.WorkID)
	if task == nil {
		// The generic scheduler also supports non-ARTEX work items.
		return nil
	}
	if err := s.m.SetTaskCompetitionLease(task.ID, lease.ID); err != nil {
		return err
	}
	queued, err := s.admitTask(task, "bootstrap")
	if err != nil {
		_ = s.m.SetTaskCompetitionLease(task.ID, "")
		return err
	}
	summary := fmt.Sprintf("比赛预算已预留 %d credits，租约 %s", lease.ReservedCredits, lease.ID)
	if queued {
		summary += "；等待 ARTEX 运行并发槽"
	}
	s.engine.emitActivity(task, db.Activity{Worker: "system", Kind: "text", Summary: summary})
	go s.maintainCompetitionLease(task, lease)
	return nil
}

func (s *Server) recordCompetitionLeaseCompletion(matchID string, lease competition.Lease) {
	if task := s.competitionTaskForWork(matchID, lease.WorkID); task != nil {
		s.engine.emitActivity(task, db.Activity{Worker: "system", Kind: "text",
			Summary: fmt.Sprintf("比赛租约 %s 已结算：%d credits（%s）", lease.ID, lease.ActualCost, lease.State)})
		if lease.State == "failed" {
			s.engine.Pause(task.ID, agent.Causef("competition_lease_failed", "比赛预算租约失败", "租约已失败结算，任务停止继续领取工作"))
		}
	}
}

func (s *Server) restoreCompetitionLeaseMonitors() {
	if s.competitionService == nil {
		return
	}
	for _, task := range s.m.List() {
		if task.Mode != "competition" {
			continue
		}
		leaseID := task.lifecycleSnapshot().CompetitionLeaseID
		if lease, ok := s.competitionService.ActiveLeaseDetails(task.CompetitionMatchID, leaseID, task.CompetitionWorkID); ok {
			go s.maintainCompetitionLease(task, lease)
		}
	}
}

// maintainCompetitionLease keeps a native task's reservation alive while it is
// queued/running and conservatively charges the full reservation at terminal
// state. This prevents a long ARTEX run from being re-leased as duplicate work.
func (s *Server) maintainCompetitionLease(task *Task, lease competition.Lease) {
	s.competitionLeaseMu.Lock()
	if _, exists := s.competitionLeaseMonitors[lease.ID]; exists {
		s.competitionLeaseMu.Unlock()
		return
	}
	s.competitionLeaseMonitors[lease.ID] = struct{}{}
	s.competitionLeaseMu.Unlock()
	defer func() {
		s.competitionLeaseMu.Lock()
		delete(s.competitionLeaseMonitors, lease.ID)
		s.competitionLeaseMu.Unlock()
	}()

	ttl := lease.ExpiresAt.Sub(lease.LeasedAt)
	if ttl < time.Second {
		ttl = time.Second
	}
	if ttl > 24*time.Hour {
		ttl = 24 * time.Hour
	}
	interval := ttl / 3
	if interval < time.Second {
		interval = time.Second
	}
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			status := task.lifecycleSnapshot().Status
			if isTerminalStatus(status) {
				_, err := s.competitionService.CompleteLease(task.CompetitionMatchID, lease.ID, competition.CompleteLeaseRequest{
					ActualCost: lease.ReservedCredits, Success: status == "done", Note: "settled from ARTEX terminal task status",
				})
				if err != nil {
					log.Printf("[competition] task %s settle lease %s: %v", task.ID, lease.ID, err)
				}
				return
			}
			seconds := int(ttl / time.Second)
			if seconds < 1 {
				seconds = 1
			}
			if _, err := s.competitionService.RenewLease(task.CompetitionMatchID, lease.ID, competition.RenewLeaseRequest{TTLSeconds: seconds}); err != nil {
				log.Printf("[competition] task %s lost lease %s: %v", task.ID, lease.ID, err)
				s.engine.Pause(task.ID, agent.Causef("competition_lease_lost", "比赛预算租约失效", "租约续期失败，任务已停止继续领取工作"))
				_ = s.m.ApplyTaskPauseOriginReason(task.ID, "competition_lease_lost", false)
				return
			}
		}
	}
}
