package actions

import (
	"metronome/internal/collector"
	"metronome/internal/modules"
	"metronome/internal/operations"
	"metronome/internal/store"
	"metronome/internal/vault"
)

// Runner executes module actions with a fresh module context and keeps the
// operation log, collector cache, and audit trail in step.
type Runner struct {
	Store     *store.Store
	Vault     *vault.Vault
	Registry  *modules.Registry
	Collector *collector.Collector
	Ops       *operations.Manager
}

func (r *Runner) Context() *modules.Context {
	return &modules.Context{Store: r.Store, Vault: r.Vault}
}

// Execute runs a module action without server bookkeeping. Schedulers and
// monitors use this when they handle their own post-run behavior.
func (r *Runner) Execute(moduleID, actionID string, input map[string]any) (any, error) {
	return r.Registry.Run(moduleID, actionID, r.Context(), input)
}

// Run executes an action synchronously, then syncs the cache and audit log.
func (r *Runner) Run(moduleID, actionID string, input map[string]any) (any, error) {
	result, err := r.Execute(moduleID, actionID, input)
	if err != nil {
		return nil, err
	}
	r.afterAction(moduleID, actionID, result)
	return result, nil
}

// Start launches a server-owned operation so the run continues after the
// request ends. Progress is bridged from module reports to the operation log.
func (r *Runner) Start(moduleID, actionID string, input map[string]any) (*operations.Handle, error) {
	if err := r.Registry.Check(moduleID, actionID); err != nil {
		return nil, err
	}
	ctx := r.Context()
	handle := r.Ops.Start(moduleID, actionID, func(report func(operations.Progress)) (any, error) {
		ctx.Report = func(p modules.Progress) {
			report(operations.Progress{Message: p.Message, Done: p.Done, Total: p.Total})
		}
		result, err := r.Registry.Run(moduleID, actionID, ctx, input)
		if err != nil {
			return nil, err
		}
		r.afterAction(moduleID, actionID, result)
		return result, nil
	})
	return handle, nil
}

// afterAction keeps the cache and audit log consistent with a finished run,
// whether it was started synchronously or as a background operation.
func (r *Runner) afterAction(moduleID, actionID string, result any) {
	if r.Collector != nil {
		if r.Collector.IsBackgroundAction(moduleID, actionID) {
			r.Collector.Record(moduleID, result)
		} else if r.Collector.Has(moduleID) && !r.Registry.IsReadOnlyAction(moduleID, actionID) {
			// A mutating action (e.g. apply) invalidates cached discovery; refresh
			// it in the background. Read-only checks do not.
			r.Collector.Refresh(moduleID)
		}
	}
	_ = r.Store.Audit("module.action", moduleID+"/"+actionID, "", "system")
}
