package window

import (
	"github.com/klarkxy/doro/internal/host"
	"github.com/klarkxy/doro/mode"
)

// The interactive session is a global, not a public CommonJS registration.
func (*windowOverlayRegistry) HelpGlobals() []string         { return []string{"session"} }
func (*deferredWindowOverlayRegistry) HelpGlobals() []string { return []string{"session"} }

// Both standalone windows and reattachable bridges expose the same global.
// Preserve the sync/async choice at each actual binding site.
func windowSessionFunc(member string, sync bool, handler mode.HostFuncHandler) *mode.HostFunc {
	summary, detail := windowSessionHelp(member)
	return mode.NewHostFunc(mode.HostFuncOptions{
		Name: "session." + member, Sync: sync, Description: summary, Detail: detail,
	}, handler)
}

func windowSessionHelp(member string) (summary, detail string) {
	switch member {
	case "status":
		return "session.status() -> {session_id, state, vm_generation, turn_count, cwd, modules, ...}",
			`Read the window's presets, capabilities, trust_mode, floor_depth, fold and color settings. has_archive is only present for a host-managed session.
Example: session.status().modules`
	case "history":
		return "session.history(limit?) -> [{turn_seq, actor, code, status, folded_result, ...}]",
			`Read public turns in order. limit selects recent turns (nonnegative integer, default 0 for all retained turns). Check value_available, preview and truncated before reusing a result. Use session.show(turn_seq) for details.
Example: session.history(3)`
	case "show":
		return "session.show(n) -> {turn_seq, actor, code, status, result, logs, rendered, ...}",
			`Read one retained turn by positive turn number. Check has_result, value_available, preview, truncated, logs_truncated, logs_dropped and error_message. Missing turns throw.
Example: session.show(1)`
	case "set":
		return "session.set(opts) -> {agent_code_fold, result_fold, color}",
			`Change display settings only. Omitted fields retain current settings. Integer fold sets both thresholds, then agent_code_fold and result_fold override individually. color is boolean. Trust and capabilities cannot be changed.
Example: session.set({result_fold: 10})`
	case "reset":
		return "session.reset() -> {action, scheduled, session_id, state, vm_generation}",
			`Schedule a fresh VM after the current turn. Live bindings are lost. The returned generation precedes the reset.
Example: session.reset()`
	case "close":
		return "session.close() -> {action, scheduled, session_id, state, vm_generation}",
			`Schedule session closure after the current turn. Live state is discarded. A host-managed close also deletes the persisted archive.
Example: session.close()`
	case "archive", "restore":
		return host.SessionHelp(member)
	}
	return "", ""
}
