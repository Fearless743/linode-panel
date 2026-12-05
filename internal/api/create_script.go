package api

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const (
	ScriptRunPending = "pending"
	ScriptRunRunning = "running"
	ScriptRunSuccess = "success"
	ScriptRunFailed  = "failed"
)

// bootScriptBootTimeout bounds how long the runner waits for the instance
// to reach "running" (cloud-init executes the script during boot).
const bootScriptBootTimeout = 5 * time.Minute

// scriptRunState is the observable state of one create-time boot-script run.
type scriptRunState struct {
	State      string `json:"state"`
	Error      string `json:"error,omitempty"`
	Host       string `json:"host,omitempty"`
	StartedAt  string `json:"started_at,omitempty"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// bootScriptRun returns a copy of the last recorded run state for an instance.
func (s *Server) bootScriptRun(instanceID int) (scriptRunState, bool) {
	s.bootScriptMu.Lock()
	defer s.bootScriptMu.Unlock()
	st, ok := s.bootScriptRuns[instanceID]
	return st, ok
}

// updateBootScriptRun mutates the recorded run state for instanceID.
func (s *Server) updateBootScriptRun(instanceID int, mutate func(*scriptRunState)) {
	s.bootScriptMu.Lock()
	defer s.bootScriptMu.Unlock()
	st, ok := s.bootScriptRuns[instanceID]
	if !ok {
		st = scriptRunState{}
		s.bootScriptRuns[instanceID] = st
	}
	mutate(&st)
	s.bootScriptRuns[instanceID] = st
}

// startBootScript launches the background tracking of a freshly created
// instance's boot script. The script was already passed as cloud-init
// user_data during instance creation; this goroutine just waits for the
// instance to reach "running" (which means cloud-init has completed).
func (s *Server) startBootScript(instanceID int, pat string, script string) {
	now := time.Now().UTC().Format(time.RFC3339)
	s.updateBootScriptRun(instanceID, func(st *scriptRunState) {
		*st = scriptRunState{State: ScriptRunPending, StartedAt: now}
	})
	go s.runBootScript(instanceID, pat)
}

// runBootScript waits for the instance to boot (cloud-init runs the script
// during boot). When the instance reaches "running" the script has completed
// and the run is marked successful; a timeout marks it failed.
func (s *Server) runBootScript(instanceID int, pat string) {
	api := s.clientFor(pat)

	bootCtx, cancelBoot := context.WithTimeout(context.Background(), bootScriptBootTimeout)
	err := s.waitForInstanceStatus(bootCtx, api, instanceID, "running")
	cancelBoot()
	if err != nil {
		s.failBootScript(instanceID, fmt.Errorf("等待实例启动失败: %w", err))
		return
	}

	s.updateBootScriptRun(instanceID, func(st *scriptRunState) {
		st.State = ScriptRunRunning
	})
	slog.Info("开机脚本执行完成（cloud-init）", "instance_id", instanceID)

	s.updateBootScriptRun(instanceID, func(st *scriptRunState) {
		st.State = ScriptRunSuccess
		st.Error = ""
		st.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	})
}

func (s *Server) failBootScript(instanceID int, err error) {
	s.updateBootScriptRun(instanceID, func(st *scriptRunState) {
		st.State = ScriptRunFailed
		st.Error = err.Error()
		st.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	})
	slog.Error("开机脚本执行失败", "instance_id", instanceID, "error", err)
}

// waitForInstanceStatus polls api until the instance reaches want or ctx ends.
func (s *Server) waitForInstanceStatus(ctx context.Context, api LinodeAPI, id int, want string) error {
	interval := s.BootScriptPollInterval
	if interval <= 0 {
		interval = 3 * time.Second
	}
	for {
		inst, err := api.GetInstance(ctx, id)
		if err != nil {
			return err
		}
		if inst.Status == want {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待实例 %d 状态 %s 超时（当前 %s）", id, want, inst.Status)
		case <-time.After(interval):
		}
	}
}
